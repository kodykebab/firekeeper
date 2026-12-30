package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/github"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	statusInterval = 5 * time.Second
	// statusRetry is the wait after a failure of the network, and refusedRetry the one after a refusal.
	statusRetry  = time.Minute
	refusedRetry = 10 * time.Minute
	// slowStart is how long an app can stay unhealthy after its deploy. An agent waits as long before it keeps the old version.
	slowStart = 2 * time.Minute
)

// The states of GitHub.
const (
	statusPending = "pending"
	statusSuccess = "success"
	statusFailure = "failure"
	statusError   = "error"
)

// statusChange is the difference between a workload and what GitHub shows. Everybody can read the text of a public repository,
// so it never has the reason of a failure.
type statusChange struct {
	store.CommitStatus
	// address is the one of the app.
	address string
	// known means that GitHub shows the same already.
	known bool
	// last means that no workload has this commit any more.
	last bool
}

// sendCommitStatuses tells GitHub about each deploy. GitHub gets a status before the controller saves it, so a crash in between
// only repeats it.
func (c *Controller) sendCommitStatuses(ctx context.Context) {
	waits, token := map[string]time.Time{}, ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(cmp.Or(c.configuration.GitHub.Interval, statusInterval)):
		}
		account, changes, err := c.statusChanges(ctx)
		if err != nil {
			if ctx.Err() == nil {
				c.log.Error("cannot compare the commit statuses", "error", err)
			}
			continue
		}
		if account.Token != token {
			token = account.Token // another token, or the switch
			clear(waits)
			c.commits.statusProblems.Clear()
		}
		for _, change := range changes {
			if time.Now().Before(waits[change.Repository]) {
				continue
			}
			err := c.sendCommitStatus(ctx, account, change)
			switch {
			case ctx.Err() != nil:
				return
			case err == nil:
				c.commits.statusProblems.Delete(change.Repository)
				continue
			case isRefusal(err):
				waits[change.Repository] = time.Now().Add(refusedRetry)
			default:
				waits[change.Repository] = time.Now().Add(statusRetry)
			}
			c.commits.statusProblems.Store(change.Repository, textOf(err))
			c.log.Error("cannot send a commit status", "repository", change.Repository, "commit", change.Commit, "error", err)
		}
	}
}

func (c *Controller) sendCommitStatus(ctx context.Context, account github.Account, change statusChange) error {
	if !change.known {
		status := github.Status{State: change.State, Context: change.Context, Description: change.Description}
		if change.address != "" {
			// The address has a name of the local network.
			private, err := account.IsPrivate(ctx, change.Repository)
			if err != nil {
				return err
			}
			if private {
				status.TargetURL = change.address
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// Finish the in-flight POST and its local receipt during an orderly shutdown.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		err := account.SetStatus(ctx, change.Repository, change.Commit, status)
		if errors.Is(err, github.ErrStatus) {
			c.log.Warn("a commit keeps its old status", "repository", change.Repository, "commit", change.Commit, "error", err)
		} else if err != nil {
			return err
		}
	}
	return c.store.Write(ctx, actorController, func(tx *store.Tx) error {
		if change.last {
			return tx.ForgetCommitStatus(change.WorkloadID)
		}
		return tx.SaveCommitStatus(change.CommitStatus)
	})
}

// statusChanges returns an empty account while the statuses are off.
func (c *Controller) statusChanges(ctx context.Context) (account github.Account, changes []statusChange, err error) {
	err = c.store.Read(ctx, func(tx *store.Tx) error {
		enabled, err := tx.SendsCommitStatuses()
		if err != nil || !enabled {
			return err
		}
		if account, err = c.savedGitHubAccount(tx); err != nil {
			return err
		}
		changes, err = c.compareStatuses(tx)
		return err
	})
	return account, changes, err
}

func (c *Controller) compareStatuses(tx *store.Tx) (changes []statusChange, err error) {
	saved, err := tx.CommitStatuses()
	if err != nil {
		return nil, err
	}
	facts, err := c.readClusterFacts(tx)
	if err != nil {
		return nil, err
	}
	commits, err := tx.Commits()
	if err != nil {
		return nil, err
	}
	workloads, err := tx.Workloads("")
	if err != nil {
		return nil, err
	}
	compare := func(wanted statusChange) {
		before := saved[wanted.WorkloadID]
		delete(saved, wanted.WorkloadID)
		if before.State == statusPending && before.Commit != wanted.Commit {
			changes = append(changes, statusChange{CommitStatus: replaced(before)})
		}
		if !settles(before, wanted.CommitStatus) {
			wanted.known = before.Commit == wanted.Commit && before.State == wanted.State && before.Description == wanted.Description
			changes = append(changes, wanted)
		}
	}
	for _, workload := range workloads {
		if repositoryOf(workload.Intent) == nil || workload.Intent.Desired == model.DesiredRemoved {
			continue
		}
		intent := workload.Intent
		if repositoryOf(intent).PullRequest == 0 && intent.Container.Build.Tests != nil {
			tests, err := tx.PullTests(intent.WorkloadID)
			if err != nil {
				return nil, err
			}
			for _, test := range tests {
				if test.Configuration != pullTestSource(intent) {
					continue
				}
				status := store.CommitStatus{
					WorkloadID: fmt.Sprintf("%s/pr/%d", intent.WorkloadID, test.Source.PullRequest),
					Repository: test.Source.Repository, Commit: test.Source.ID, DeployID: test.ID,
					Context: fmt.Sprintf("firekeeper/%s/%s (tests)", intent.Stack, intent.Name),
				}
				switch (deployService{c}).pullTestState(test) {
				case pb.DeployState_DEPLOY_STATE_SUCCEEDED:
					status.State, status.Description = statusSuccess, "Tests passed"
				case pb.DeployState_DEPLOY_STATE_FAILED:
					status.State, status.Description = statusFailure, "Tests failed"
				case pb.DeployState_DEPLOY_STATE_STOPPED:
					status.State, status.Description = statusError, "Somebody stopped the tests"
				default:
					status.State, status.Description = statusPending, "Firekeeper tests this commit"
				}
				compare(statusChange{CommitStatus: status})
			}
		}
		wanted, found, err := c.wantedStatus(tx, workload, commits[workload.Intent.WorkloadID], facts)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		compare(wanted)
	}
	for _, left := range saved {
		pending := left.State == statusPending
		if pending {
			left = replaced(left)
		}
		changes = append(changes, statusChange{CommitStatus: left, known: !pending, last: true})
	}
	return changes, nil
}

// replaced ends a status that would stay pending for ever.
func replaced(status store.CommitStatus) store.CommitStatus {
	status.State, status.Description = statusError, "Another version took its place"
	return status
}

// settles reports whether the saved status stays. An app that fails a week after its deploy says nothing about the commit.
func settles(before, wanted store.CommitStatus) bool {
	if before == wanted {
		return true
	}
	if before.DeployID != wanted.DeployID || before.Commit != wanted.Commit {
		return false
	}
	return before.State == statusSuccess || before.State == statusFailure && wanted.State == statusPending
}

// wantedStatus finds nothing for a workload that runs no commit.
func (c *Controller) wantedStatus(tx *store.Tx, workload store.Workload, commit store.Commit, facts clusterFacts) (statusChange, bool, error) {
	intent := workload.Intent
	repository := repositoryOf(intent).Name
	name, err := statusContext(tx, intent)
	if err != nil {
		return statusChange{}, false, err
	}
	deploys, err := tx.Deploys(intent.WorkloadID)
	if err != nil {
		return statusChange{}, false, err
	}
	wanted := statusChange{CommitStatus: store.CommitStatus{WorkloadID: intent.WorkloadID, Repository: repository, Context: name}}
	index := slices.IndexFunc(deploys, func(deploy store.Deploy) bool {
		return deploy.Source != nil && deploy.Source.Repository == repository
	})
	retries := !commit.RetryAt.IsZero()
	if retries && (index < 0 || commit.TriedAt.After(deploys[index].At)) {
		wanted.Commit = commit.ID
		wanted.State, wanted.Description = statusPending, "Waits for a node that can build"
		return wanted, true, nil
	}
	if index < 0 {
		return wanted, false, nil
	}
	deploy := deploys[index]
	wanted.Commit, wanted.DeployID = deploy.Source.ID, deploy.ID
	state := (deployService{c}).deployState(deploy)
	if deploy.BeforeDeploy == "unknown" {
		if state == pb.DeployState_DEPLOY_STATE_RUNNING {
			wanted.State, wanted.Description = statusPending, "Running the pre-deploy command"
		} else {
			wanted.State, wanted.Description = statusError, "Pre-deploy command result unknown"
		}
		return wanted, true, nil
	}
	switch state {
	case pb.DeployState_DEPLOY_STATE_STOPPED:
		wanted.State, wanted.Description = statusError, "Somebody stopped the build"
	case pb.DeployState_DEPLOY_STATE_SUCCEEDED:
		if intent.Container.Image != deploy.Image {
			return wanted, false, nil // after a rollback, for example
		}
		node, err := tx.Node(workload.NodeID)
		if err != nil {
			return wanted, false, err
		}
		view := c.workloadView(node, workload, facts)
		wanted.State, wanted.Description = versionStatus(intent, view, time.Since(deploy.EndedAt))
		if wanted.State == statusSuccess {
			wanted.address = view.GetUrl()
		}
	case pb.DeployState_DEPLOY_STATE_FAILED:
		if c.buildingCommit(intent.WorkloadID) {
			// The build has ended but its GitHub result has not been saved yet.
			wanted.State, wanted.Description = statusPending, "Firekeeper builds this commit"
			break
		}
		if commit.ID == wanted.Commit && commit.WaitingFor != "" && commit.Source == sourceOf(intent) {
			wanted.State, wanted.Description = statusPending, "Waiting for GitHub checks"
			break
		}
		if deploy.BeforeDeploy != "" {
			wanted.State, wanted.Description = statusFailure, "Deployment failed after the build"
			break
		}
		if commit.ID != deploy.Source.ID || !retries {
			wanted.State, wanted.Description = statusFailure, "The build failed"
			break
		}
		fallthrough
	default: // an interrupted build starts again
		wanted.State, wanted.Description = statusPending, "Firekeeper builds this commit"
	}
	return wanted, true, nil
}

// versionStatus describes an app that has the image of the commit.
func versionStatus(intent model.Intent, view *pb.Workload, age time.Duration) (state, description string) {
	const starts = "The new version starts"
	switch view.GetSummary() {
	case pb.Summary_SUMMARY_RUNNING:
		if intent.Health != nil && view.GetStatus().GetHealth() == pb.Health_HEALTH_UNSPECIFIED {
			return statusPending, starts
		}
		return statusSuccess, "The new version runs"
	case pb.Summary_SUMMARY_ASLEEP:
		return statusSuccess, "The new version runs"
	case pb.Summary_SUMMARY_READY, pb.Summary_SUMMARY_FAILED: // a failed run can be one of the old version
		return statusSuccess, "The next run uses the new version"
	case pb.Summary_SUMMARY_UNHEALTHY:
		if age < slowStart {
			return statusPending, starts
		}
		return statusFailure, "The new version is not healthy"
	case pb.Summary_SUMMARY_BLOCKED:
		return statusFailure, "The new version does not run"
	case pb.Summary_SUMMARY_STOPPED:
		return statusPending, "The app is stopped"
	}
	return statusPending, starts
}

// statusContext is the same for each pull request, so a rule on GitHub can require it.
func statusContext(tx *store.Tx, intent model.Intent) (string, error) {
	parent, err := previewParent(tx, intent.Stack)
	if err != nil || parent == "" {
		return fmt.Sprintf("firekeeper/%s/%s", intent.Stack, intent.Name), err
	}
	return fmt.Sprintf("firekeeper/%s/%s (preview)", parent, intent.Name), nil
}
