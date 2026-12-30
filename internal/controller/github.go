package controller

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/github"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/source"
)

const (
	gitHubTokenName = "github/token"
	commitInterval  = time.Minute
	// publicInterval is the shortest regular wait without a token.
	publicInterval = 10 * time.Minute
	// commitRetry is for a build that ended early, because the next one downloads the source again.
	commitRetry = 10 * time.Minute
	archivePart = 256 << 10
)

var errNewSource = errors.New("the manifest names another source since the start of the build")

// GitHubAPI replaces the API of GitHub in a test.
type GitHubAPI struct {
	URL      string
	Interval time.Duration
}

// commits are the builds of new commits that run now.
type commits struct {
	building sync.Map // the IDs of the workloads
	// previewProblems says for a stack why its pull requests are unknown.
	previewProblems sync.Map
	// statusProblems says for a repository why GitHub does not take a status.
	statusProblems sync.Map
	// pullProblems reports an unreadable list without hiding the state of the branch.
	pullProblems sync.Map
	// now starts a look at the repositories at once.
	now chan struct{}
}

func (c *commits) lookNow() {
	select {
	case c.now <- struct{}{}:
	default:
	}
}

// followRepositories deploys each new commit. It asks GitHub, because GitHub cannot reach a controller that is not public.
func (c *Controller) followRepositories(ctx context.Context) {
	var builds sync.WaitGroup
	defer builds.Wait()
	for {
		interval, err := c.checkRepositories(ctx, &builds)
		if err != nil && ctx.Err() == nil {
			c.log.Error("cannot look for new commits", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-c.commits.now:
		case <-time.After(interval):
		}
	}
}

// followed is a workload whose source is a repository.
type followed struct {
	intent model.Intent
	commit store.Commit
}

func (c *Controller) checkRepositories(ctx context.Context, builds *sync.WaitGroup) (time.Duration, error) {
	account, err := c.gitHubAccount(ctx)
	if err != nil {
		return commitInterval, err
	}
	interval := commitInterval
	if c.configuration.GitHub.Interval > 0 {
		interval = c.configuration.GitHub.Interval
	} else if account.Token == "" {
		interval = publicInterval
	}
	lists := pullLists{}
	problems := []error{c.keepPreviews(ctx, account, lists)}
	apps, err := c.followedApps(ctx)
	if err != nil {
		return interval, err
	}
	type answer struct {
		commit string
		err    error
	}
	answers := map[model.Repository]answer{}
	checkCalls := 0
	for _, app := range apps {
		wanted := *app.intent.Container.Build.GitHub
		wanted.Directory = ""
		found, known := answers[wanted]
		if !known {
			found.commit, found.err = newestCommit(ctx, account, wanted)
			answers[wanted] = found
			if found.err != nil && !isRefusal(found.err) {
				problems = append(problems, found.err)
			}
		}
		if checks := app.intent.Container.Build.WaitFor; checks != nil {
			if len(checks.Workflows) > 0 {
				checkCalls++
			}
			if len(checks.Statuses) > 0 {
				checkCalls++
			}
		}
		problems = append(problems, c.followCommit(ctx, builds, account, app, found.commit, found.err))
	}
	for _, app := range apps {
		repository := repositoryOf(app.intent)
		if repository.PullRequest == 0 {
			problems = append(problems, c.checkPullTests(ctx, builds, account, lists, app))
		}
	}
	if account.Token == "" && c.configuration.GitHub.Interval == 0 {
		// An anonymous account has 60 calls an hour. A list costs at least one more call per branch.
		interval = max(interval, time.Duration(len(answers)+len(lists)+checkCalls)*time.Minute)
	}
	return interval, errors.Join(problems...)
}

// newestCommit returns nothing for a pull request that is closed.
func newestCommit(ctx context.Context, account github.Account, repository model.Repository) (string, error) {
	if repository.PullRequest == 0 {
		return account.Commit(ctx, repository.Name, repository.Branch)
	}
	request, err := account.PullRequest(ctx, repository.Name, repository.PullRequest)
	switch {
	case err != nil:
		return "", err
	case !request.IsFrom(repository.Name):
		// Its author could be anybody, and the build runs their code.
		return "", github.Refusal("the pull request comes from another repository")
	case !request.IsOpen():
		return "", nil
	}
	if !request.CanTest(repository.Name) {
		return "", github.Refusal("the pull request has no valid head commit")
	}
	return request.Head.SHA, nil
}

func isRefusal(err error) bool {
	_, refused := errors.AsType[github.Refusal](err)
	return refused || errors.Is(err, github.ErrToken)
}

func (c *Controller) buildingCommit(id string) bool {
	_, building := c.commits.building.Load(id)
	return building
}

// followCommit starts a build only after the configured GitHub results pass for this head.
func (c *Controller) followCommit(ctx context.Context, builds *sync.WaitGroup, account github.Account, app followed, commit string, problem error) error {
	id, refusal := app.intent.WorkloadID, ""
	saved, wanted := app.commit, sourceOf(app.intent)
	checks := app.intent.Container.Build.WaitFor
	if saved.Unconfirmed || c.buildingCommit(id) {
		return nil
	}
	if problem != nil && checks != nil && saved.Source == wanted && saved.WaitingFor != "" {
		return c.waitForChecks(ctx, app, saved, textOf(problem))
	}
	switch {
	case isRefusal(problem):
		refusal = problem.Error()
	case problem != nil:
		return nil
	}
	if refusal != app.commit.Refusal {
		if err := c.saveRefusal(ctx, id, refusal); err != nil {
			return err
		}
	}
	retry := !saved.RetryAt.IsZero() && time.Now().After(saved.RetryAt)
	if refusal != "" || commit == "" || saved.Source == wanted && saved.ID == commit && saved.WaitingFor == "" && !retry {
		return nil
	}
	if checks != nil {
		if saved.ID != commit || saved.Source != wanted || saved.WaitingFor == "" {
			saved = store.Commit{WorkloadID: id, Source: wanted, ID: commit, TriedAt: time.Now()}
		}
		deadline := saved.TriedAt.Add(time.Duration(checks.Timeout))
		if !time.Now().Before(deadline) {
			return c.waitForChecks(ctx, app, saved, saved.WaitingFor)
		}
		checking, cancel := context.WithDeadline(ctx, deadline)
		missing, err := account.Checks(checking, repositoryOf(app.intent).Name, commit, checks)
		cancel()
		if err != nil {
			missing = textOf(err)
		}
		if missing != "" || !time.Now().Before(deadline) {
			return c.waitForChecks(ctx, app, saved, missing)
		}
	}
	c.commits.building.Store(id, true)
	builds.Go(func() {
		defer c.fleet.ring()
		defer c.commits.building.Delete(id)
		if err := c.deployCommit(ctx, account, app, commit); err != nil && ctx.Err() == nil {
			c.log.Error("cannot save the build of a commit", "stack", app.intent.Stack, "workload", app.intent.Name, "error", err)
		}
	})
	return nil
}

// waitForChecks keeps one deadline for a head even when the missing result changes or GitHub goes away.
func (c *Controller) waitForChecks(ctx context.Context, app followed, commit store.Commit, missing string) error {
	timeout := app.intent.Container.Build.WaitFor.Timeout
	commit.WaitingFor = missing
	if !time.Now().Before(commit.TriedAt.Add(time.Duration(timeout))) {
		commit.WaitingFor = ""
		commit.Problem = fmt.Sprintf("timed out after %s waiting for GitHub: %s", timeout, cmp.Or(missing, "deadline reached"))
	}
	if commit == app.commit {
		return nil
	}
	defer c.fleet.ring()
	return c.saveCommitResult(ctx, app, commit)
}

func (c *Controller) saveRefusal(ctx context.Context, workloadID, refusal string) error {
	defer c.fleet.ring()
	return c.store.Write(ctx, actorController, func(tx *store.Tx) error {
		saved, err := tx.Commits()
		if err != nil {
			return err
		}
		commit := saved[workloadID]
		commit.WorkloadID, commit.Refusal = workloadID, refusal
		return tx.SaveCommit(commit)
	})
}

// deployCommit builds and deploys a commit, and saves the result. A recorded command prevents replay after a crash.
func (c *Controller) deployCommit(ctx context.Context, account github.Account, app followed, id string) error {
	intent := app.intent
	repository := intent.Container.Build.GitHub
	ctx = asGitHub(ctx, repository.Name+"@"+id[:7])
	commit := newCommit{
		record: store.Commit{WorkloadID: intent.WorkloadID, Source: sourceOf(intent), ID: id, TriedAt: time.Now()},
		source: store.DeployedCommit{Repository: repository.Name, PullRequest: repository.PullRequest, ID: id},
	}
	details, err := account.Details(ctx, repository.Name, id)
	if err != nil {
		c.log.Warn("cannot read the title of a commit", "repository", repository.Name, "commit", id, "error", err)
	}
	commit.source.Title, commit.source.Author = details.Title, details.Author
	start := &pb.DeployStart{Change: &pb.Change{RequestId: uuid.NewString()}, WorkloadId: intent.WorkloadID}
	retry := time.Duration(0) // the next look can try again when no node could build
	_, err = deployService{c}.deploy(ctx, start, &commit, func(ctx context.Context, open *build, _ *pb.DeployAccepted) error {
		retry = commitRetry
		go open.sendCommit(ctx, account, *intent.Container.Build, id)
		return nil
	}, func([]byte) error { return nil })
	if err == nil || ctx.Err() != nil || errors.Is(err, errBusy) || errors.Is(err, errNewSource) || errors.Is(err, store.ErrNotFound) {
		return ctx.Err() // the next look starts what is still necessary
	}
	if pending, ok := errors.AsType[pendingChecks](err); ok {
		if app.commit.ID == id && app.commit.Source == commit.record.Source && app.commit.WaitingFor != "" {
			commit.record.TriedAt = app.commit.TriedAt
		} else {
			commit.record.TriedAt = time.Now()
		}
		return c.waitForChecks(ctx, app, commit.record, string(pending))
	}
	if _, stopped := errors.AsType[stoppedBuild](err); stopped {
		return nil
	}
	if retryBuild(err) {
		commit.record.RetryAt = time.Now().Add(retry)
	}
	commit.record.Problem = textOf(err)
	return c.saveCommitResult(ctx, app, commit.record)
}

type pendingChecks string

func (p pendingChecks) Error() string { return "waiting for GitHub: " + string(p) }

// verifyCommit catches a new head or a rerun during the build before the image can change.
func (c *Controller) verifyCommit(ctx context.Context, intent model.Intent, id string) error {
	account, err := c.gitHubAccount(ctx)
	if err != nil {
		return err
	}
	repository := repositoryOf(intent)
	head, err := newestCommit(ctx, account, *repository)
	if err != nil {
		return pendingChecks(textOf(err))
	}
	if head != id {
		return errNewSource
	}
	missing, err := account.Checks(ctx, repository.Name, id, intent.Container.Build.WaitFor)
	if err != nil {
		return pendingChecks(textOf(err))
	}
	if missing != "" {
		return pendingChecks(missing)
	}
	return nil
}

// retryBuild distinguishes an interrupted transfer from a failure of the source or its tests.
func retryBuild(err error) bool {
	_, failed := errors.AsType[failedBuild](err)
	return !failed && !errors.Is(err, errTooLarge) && !errors.Is(err, source.ErrNoDirectory)
}

func (c *Controller) saveCommitResult(ctx context.Context, app followed, commit store.Commit) error {
	intent := app.intent
	return c.store.Write(ctx, actorController, func(tx *store.Tx) error {
		workload, err := tx.Workload(intent.WorkloadID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if repositoryOf(workload.Intent) == nil || sourceOf(workload.Intent) != commit.Source {
			return nil
		}
		before, err := tx.Commits()
		if err != nil {
			return err
		}
		old := before[intent.WorkloadID]
		if old.Unconfirmed && !old.TriedAt.Equal(commit.TriedAt) {
			return nil // a stale poll cannot clear a later command
		}
		if app.commit.Source != "" && old.Source == "" {
			return nil // a manual retry arrived while GitHub answered
		}
		if err := tx.SaveCommit(commit); err != nil {
			return err
		}
		if commit.WaitingFor != "" || commit.Stopped || old.ID == commit.ID && old.Problem == commit.Problem {
			return nil // a repeat is no news, and a stop has its own event
		}
		node, err := tx.Node(workload.NodeID)
		if err != nil {
			return err
		}
		return tx.AddEvent(store.Event{
			Kind: "deploy.failed", Node: node.Name, Stack: intent.Stack, Workload: intent.Name, Severity: store.SeverityWarning,
			Message: "cannot deploy the commit " + commit.ID[:7] + " of " + intent.Container.Build.GitHub.Name,
		})
	})
}

// sendCommit downloads a commit and gives the directory of the app to the node.
func (b *build) sendCommit(ctx context.Context, account github.Account, wanted model.Build, commit string) {
	repository := wanted.GitHub
	err := func() error {
		ignored, err := account.File(ctx, repository.Name, commit, path.Join(repository.Directory, ".dockerignore"))
		if err != nil {
			return err
		}
		archive, err := account.Archive(ctx, repository.Name, commit)
		if err != nil {
			return err
		}
		defer archive.Close()
		parts := bufio.NewWriterSize(archiveWriter{b}, archivePart)
		if err := source.Repack(parts, archive, repository.Directory, ignored, wanted.Dockerfile); err != nil {
			return err
		}
		return parts.Flush()
	}()
	if err != nil {
		b.fail(err)
		return
	}
	close(b.archive)
}

type archiveWriter struct{ build *build }

// Write copies the data, because the caller uses its buffer again.
func (w archiveWriter) Write(data []byte) (int, error) {
	return len(data), w.build.pass(bytes.Clone(data))
}

func (c *Controller) gitHubAccount(ctx context.Context) (account github.Account, err error) {
	err = c.store.Read(ctx, func(tx *store.Tx) error {
		account, err = c.savedGitHubAccount(tx)
		return err
	})
	return account, err
}

func (c *Controller) savedGitHubAccount(tx *store.Tx) (github.Account, error) {
	account := github.Account{URL: c.gitHubURL()}
	encrypted, err := tx.GitHubToken()
	if err != nil || encrypted == nil {
		return account, err
	}
	token, err := c.secrets.open(gitHubTokenName, encrypted)
	account.Token = string(token)
	return account, err
}

func (c *Controller) gitHubURL() string {
	if c.configuration.GitHub.URL != "" {
		return c.configuration.GitHub.URL
	}
	return github.URL
}

func (c *Controller) followedApps(ctx context.Context) (apps []followed, err error) {
	err = c.store.Read(ctx, func(tx *store.Tx) error {
		saved, err := tx.Commits()
		if err != nil {
			return err
		}
		workloads, err := tx.Workloads("")
		for _, workload := range workloads {
			repository, desired := repositoryOf(workload.Intent), workload.Intent.Desired
			// Nobody looks at a preview that is stopped.
			if repository != nil && desired != model.DesiredRemoved && (repository.PullRequest == 0 || desired == model.DesiredRunning) {
				commit := saved[workload.Intent.WorkloadID]
				commit.WorkloadID = workload.Intent.WorkloadID
				apps = append(apps, followed{intent: workload.Intent, commit: commit})
			}
		}
		return err
	})
	return apps, err
}

func repositoryOf(intent model.Intent) *model.Repository {
	if intent.Container == nil || intent.Container.Build == nil {
		return nil
	}
	return intent.Container.Build.GitHub
}

func sourceOf(intent model.Intent) string {
	return buildSource(intent.Container.Build)
}

func buildSource(build *model.Build) string {
	content, _ := json.Marshal(build) // this type always has a form in JSON
	return string(content)
}

// commitFindings reports each app whose newest commit does not run.
func (c *Controller) commitFindings(tx *store.Tx) ([]finding, error) {
	commits, err := tx.Commits()
	if err != nil {
		return nil, err
	}
	workloads, err := tx.Workloads("")
	if err != nil {
		return nil, err
	}
	var findings []finding
	for _, workload := range workloads {
		intent := workload.Intent
		commit, known := commits[intent.WorkloadID]
		if !known || repositoryOf(intent) == nil {
			continue
		}
		found := finding{category: "deployments", id: "commit/" + intent.WorkloadID, condition: conditionGood,
			problem: model.Problem{Name: "The deploy of " + intent.Stack + "/" + intent.Name, Stack: intent.Stack, Workload: intent.Name}}
		switch {
		case commit.Refusal != "":
			found.condition, found.problem.Text = conditionBad, "cannot read its repository"
		case commit.Unconfirmed && c.buildingCommit(intent.WorkloadID), commit.Stopped, commit.WaitingFor != "":
			found.condition = conditionUnknown
		case commit.Problem != "":
			found.condition, found.problem.Text = conditionBad, "failed"
		}
		findings = append(findings, found)
	}
	return findings, nil
}
