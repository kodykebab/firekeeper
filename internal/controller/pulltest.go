package controller

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/github"
	"github.com/kodykebab/firekeeper/internal/model"
)

// pullLists shares one answer per branch between previews and tests for this poll.
type pullLists map[model.Repository]struct {
	requests []github.PullRequest
	err      error
}

func (lists pullLists) requests(ctx context.Context, account github.Account, repository model.Repository) ([]github.PullRequest, error) {
	repository.Directory = ""
	answer, found := lists[repository]
	if !found {
		answer.requests, answer.err = account.PullRequests(ctx, repository.Name, repository.Branch)
		lists[repository] = answer
	}
	return answer.requests, answer.err
}

// A deploy requirement does not change the tests of a pull request.
func pullTestSource(intent model.Intent) string {
	build := *intent.Container.Build
	build.WaitFor, build.BeforeDeploy = nil, nil
	return buildSource(&build)
}

// checkPullTests starts at most one test per app per poll. A failed listing leaves every result alone.
func (c *Controller) checkPullTests(ctx context.Context, builds *sync.WaitGroup, account github.Account, lists pullLists, app followed) error {
	intent := app.intent
	id := intent.WorkloadID
	repository := *repositoryOf(intent)
	var requests []github.PullRequest
	if intent.Container.Build.Tests != nil {
		var err error
		requests, err = lists.requests(ctx, account, repository)
		if err != nil {
			c.commits.pullProblems.Store(id, textOf(err))
			if isRefusal(err) {
				return nil
			}
			return err
		}
	}
	c.commits.pullProblems.Delete(id)
	wanted := map[int]github.PullRequest{}
	for _, request := range requests {
		wanted[request.Number] = request
	}
	configuration := pullTestSource(intent)
	var cancel []*build
	err := c.store.Write(ctx, actorController, func(tx *store.Tx) error {
		if len(wanted) > 0 {
			if err := excludePreviews(tx, intent, wanted); err != nil {
				return err
			}
		}
		saved, err := tx.PullTests(id)
		if err != nil {
			return err
		}
		for _, test := range saved {
			number := test.Source.PullRequest
			request, open := wanted[number]
			running := c.fleet.build(test.ID)
			if open && test.Configuration == configuration && test.Source.ID == request.Head.SHA {
				if running != nil || !test.EndedAt.IsZero() && (test.RetryAt.IsZero() || time.Now().Before(test.RetryAt)) {
					delete(wanted, number)
				}
				continue
			}
			if running != nil {
				cancel = append(cancel, running)
			}
			if err := tx.ForgetPullTest(test.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, open := range cancel {
		open.fail(errNewSource)
	}
	if _, busy := c.commits.building.Load(id); busy || len(wanted) == 0 {
		return nil
	}
	for _, request := range requests {
		if next, ok := wanted[request.Number]; ok {
			return c.startPullTest(ctx, builds, account, intent, next)
		}
	}
	return nil
}

// excludePreviews also recognizes a stopped preview that already tested this head.
func excludePreviews(tx *store.Tx, intent model.Intent, wanted map[int]github.PullRequest) error {
	previews, err := tx.Previews()
	if err != nil {
		return err
	}
	for _, preview := range previews {
		request, open := wanted[preview.Number]
		if !open || preview.Parent != intent.Stack || preview.Repository != repositoryOf(intent).Name {
			continue
		}
		workloads, err := tx.Workloads(preview.Stack)
		if err != nil {
			return err
		}
		for _, workload := range workloads {
			previewIntent := workload.Intent
			repository := repositoryOf(previewIntent)
			if previewIntent.Name != intent.Name || repository == nil || repository.Name != preview.Repository || repository.PullRequest != preview.Number || previewIntent.Desired == model.DesiredRemoved {
				continue
			}
			if previewIntent.Desired == model.DesiredRunning {
				delete(wanted, preview.Number)
				continue
			}
			commits, err := tx.Commits()
			if err != nil {
				return err
			}
			saved := commits[previewIntent.WorkloadID]
			if saved.ID == request.Head.SHA && saved.Source == sourceOf(previewIntent) && saved.RetryAt.IsZero() && saved.WaitingFor == "" && (previewIntent.Container.Build.WaitFor == nil || saved.Problem == "") &&
				repository.Directory == repositoryOf(intent).Directory && reflect.DeepEqual(previewIntent.Container.Build.Tests, intent.Container.Build.Tests) {
				delete(wanted, preview.Number)
			}
		}
	}
	return nil
}

func (c *Controller) startPullTest(ctx context.Context, builds *sync.WaitGroup, account github.Account, intent model.Intent, request github.PullRequest) error {
	repository := repositoryOf(intent).Name
	ctx = asGitHub(ctx, fmt.Sprintf("%s#%d", repository, request.Number))
	service := deployService{c}
	id := intent.WorkloadID
	current, node, _, err := service.prepareDeploy(ctx, &pb.DeployStart{WorkloadId: id}, true)
	if err != nil {
		c.commits.pullProblems.Store(id, textOf(err))
		return nil
	}
	if pullTestSource(current) != pullTestSource(intent) {
		return nil
	}
	tests, err := c.buildTests(ctx, current)
	if err != nil {
		c.commits.pullProblems.Store(id, textOf(err))
		return err
	}
	open, err := c.fleet.openBuild(ctx, node, id, *current.Container.Build, tests, true)
	if errors.Is(err, errBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	test := store.PullTest{
		Deploy: store.Deploy{ID: open.id, WorkloadID: id, Node: node.Name,
			Source: &store.DeployedCommit{Repository: repository, PullRequest: request.Number, ID: request.Head.SHA, Title: request.Title}},
		Configuration: pullTestSource(current),
	}
	if err := c.store.Write(ctx, actorController, func(tx *store.Tx) error { return tx.StartPullTest(test) }); err != nil {
		c.fleet.closeBuild(open)
		return err
	}
	c.fleet.ring()
	builds.Go(func() {
		defer c.fleet.ring()
		defer c.fleet.closeBuild(open)
		limits := node.BuildLimits.OrDefault(node.Information.MemoryBytes)
		building, cancel := context.WithTimeout(ctx, limits.Time+deployMargin)
		defer cancel()
		go open.sendCommit(building, account, *current.Container.Build, request.Head.SHA)
		_, err := service.followBuild(building, open, func([]byte) error { return nil })
		cancel()
		if ctx.Err() != nil || errors.Is(err, errNewSource) || errors.Is(err, errBusy) {
			return
		}
		if err != nil {
			test.Problem = textOf(err)
			_, test.Stopped = errors.AsType[stoppedBuild](err)
			if !test.Stopped && retryBuild(err) {
				test.RetryAt = time.Now().Add(commitRetry)
			}
		}
		if err := c.store.Write(ctx, actorController, func(tx *store.Tx) error { return tx.EndPullTest(test, open.log.end()) }); err != nil && ctx.Err() == nil {
			c.log.Error("cannot save the tests of a pull request", "stack", intent.Stack, "workload", intent.Name, "error", err)
		}
	})
	return nil
}
