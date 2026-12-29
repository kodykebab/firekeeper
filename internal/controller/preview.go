package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/github"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

// previewed is a stack that gets a copy for each open pull request.
type previewed struct {
	manifest.Stack
	revision uint64
}

// keepPreviews makes the previews match the open pull requests. A preview is a normal stack, so followCommit builds its
// apps. It is removed only after GitHub says that the pull request is closed. Without this answer it only stops.
func (c *Controller) keepPreviews(ctx context.Context, account github.Account) error {
	parents, saved, err := c.previewedStacks(ctx)
	if err != nil {
		return err
	}
	var problems []error
	open := map[string]bool{}
	for _, parent := range parents {
		repository := parent.Repository()
		requests, err := account.PullRequests(ctx, repository.Name, repository.Branch)
		if err == nil {
			c.commits.previewProblems.Delete(parent.Name)
		} else {
			c.commits.previewProblems.Store(parent.Name, textOf(err))
			if !isRefusal(err) {
				problems = append(problems, err)
			}
			saved = slices.DeleteFunc(saved, func(preview store.Preview) bool { return preview.Parent == parent.Name }) // they stay as they are
			continue
		}
		requests = slices.DeleteFunc(requests, func(request github.PullRequest) bool { return !request.IsFrom(repository.Name) || !request.IsOpen() })
		for index, request := range requests {
			preview := store.Preview{Stack: fmt.Sprintf("%s-pr-%d", parent.Name, request.Number), Parent: parent.Name}
			if index >= parent.Previews {
				open[preview.Stack] = true
				continue
			}
			if index := slices.IndexFunc(saved, func(other store.Preview) bool { return other.Stack == preview.Stack }); index >= 0 {
				preview = saved[index]
				saved = slices.Delete(saved, index, index+1)
			}
			preview.Number, preview.Title, preview.Repository = request.Number, request.Title, repository.Name
			problems = append(problems, c.openPreview(asGitHub(ctx, fmt.Sprintf("%s#%d", repository.Name, request.Number)), parent, preview))
		}
	}
	for _, old := range saved {
		problems = append(problems, c.endPreview(asGitHub(ctx, fmt.Sprintf("%s#%d", old.Repository, old.Number)), account, old, open[old.Stack]))
	}
	return errors.Join(problems...)
}

// asGitHub gives a change the rights of the admin who chose the repository.
func asGitHub(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, callerContext{}, caller{store.Device{ID: "github", Name: name, Approved: true, Grants: []store.Grant{{Role: store.RoleAdmin}}}})
}

func (c *Controller) previewedStacks(ctx context.Context) (parents []previewed, saved []store.Preview, err error) {
	err = c.store.Read(ctx, func(tx *store.Tx) error {
		names, err := tx.StackNames()
		if err != nil {
			return err
		}
		for _, name := range names {
			stack, err := tx.Stack(name)
			if err != nil {
				return err
			}
			if stack.Previews == 0 {
				continue
			}
			node, err := tx.Node(stack.NodeID)
			if err != nil {
				return err
			}
			workloads, err := tx.Workloads(name)
			if err != nil {
				return err
			}
			parent := previewed{Stack: manifestOf(stack, node, workloads), revision: stack.Revision}
			if parent.Repository() != nil { // a person can remove the last app from GitHub
				parents = append(parents, parent)
			}
		}
		saved, err = tx.Previews()
		return err
	})
	return parents, saved, err
}

// openPreview creates the preview, or changes it after a change of the parent. A second run after a crash finds the same
// stack and changes nothing.
func (c *Controller) openPreview(ctx context.Context, parent previewed, preview store.Preview) error {
	before, exists, err := c.previewState(ctx, preview.Stack)
	switch {
	case err != nil:
		return err
	case !exists && preview.Revision != 0 && !preview.Closed:
		return nil // a person removed it
	case exists && preview.Revision == parent.revision && !preview.Closed && preview.Problem == "":
		return c.savePreview(ctx, preview)
	}
	problem := c.applyPreview(ctx, parent, preview, before, exists)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if preview.Problem = textOf(problem); problem == nil {
		preview.Revision, preview.Closed = parent.revision, false
	}
	return c.savePreview(ctx, preview)
}

// previewContext marks the changes that Firekeeper itself makes to a preview. Only these create volumes that it can delete.
type previewContext struct{}

func (c *Controller) applyPreview(ctx context.Context, parent previewed, preview store.Preview, before manifest.Stack, exists bool) error {
	if exists && !isPreview(before, preview) {
		return invalid("another stack has the name %s", preview.Stack)
	}
	wanted := parent.Preview(preview.Stack, preview.Number)
	if exists {
		wanted.Node = before.Node // the preview stays when the parent moves
	}
	text, err := manifest.Export(wanted)
	if err != nil {
		return err
	}
	ctx = context.WithValue(ctx, previewContext{}, true)
	stacks := stackService{c}
	plan, err := stacks.Plan(ctx, connect.NewRequest(&pb.PlanRequest{Manifest: string(text)}))
	if err != nil {
		return err
	}
	_, err = stacks.Apply(ctx, connect.NewRequest(&pb.ApplyRequest{
		Change: &pb.Change{RequestId: uuid.NewString()}, Manifest: string(text), Revisions: map[string]uint64{preview.Stack: plan.Msg.GetStacks()[0].GetRevision()},
	}))
	if err != nil || !preview.Closed {
		return err
	}
	return c.setPreviewState(ctx, preview.Stack, model.DesiredRunning)
}

func isPreview(stack manifest.Stack, preview store.Preview) bool {
	repository := stack.Repository()
	return repository != nil && repository.PullRequest == preview.Number && repository.Name == preview.Repository
}

// endPreview removes the preview of a closed pull request and stops the one of an open pull request.
func (c *Controller) endPreview(ctx context.Context, account github.Account, preview store.Preview, open bool) error {
	present, exists, err := c.previewState(ctx, preview.Stack)
	if err != nil {
		return err
	}
	if !exists || !isPreview(present, preview) {
		return c.store.Write(ctx, actorController, func(tx *store.Tx) error { return tx.ForgetPreview(preview.Stack) })
	}
	if !open {
		request, err := account.PullRequest(ctx, preview.Repository, preview.Number)
		if err != nil && !isRefusal(err) {
			return err
		}
		if err == nil && request.IsClosed() {
			return c.removePreview(ctx, preview.Stack)
		}
	}
	if preview.Closed {
		return nil // a person can start it again
	}
	if err := c.setPreviewState(ctx, preview.Stack, model.DesiredStopped); err != nil {
		return err
	}
	preview.Closed, preview.Problem = true, ""
	return c.savePreview(ctx, preview)
}

// removePreview keeps the record until the next look, so a crash in between changes nothing.
func (c *Controller) removePreview(ctx context.Context, name string) error {
	var revision uint64
	if err := c.store.Read(ctx, func(tx *store.Tx) error {
		stack, err := tx.Stack(name)
		revision = stack.Revision
		return err
	}); err != nil {
		return err
	}
	_, err := stackService{c}.Remove(ctx, connect.NewRequest(&pb.RemoveRequest{Change: &pb.Change{RequestId: uuid.NewString()}, Stack: name, Revision: revision}))
	return err
}

func (c *Controller) setPreviewState(ctx context.Context, stack string, wanted model.DesiredState) error {
	var targets []*pb.Target
	err := c.store.Read(ctx, func(tx *store.Tx) error {
		workloads, err := tx.Workloads(stack)
		for _, workload := range workloads {
			if desired := workload.Intent.Desired; desired != wanted && desired != model.DesiredRemoved {
				targets = append(targets, &pb.Target{WorkloadId: workload.Intent.WorkloadID, ExpectedGeneration: workload.Intent.Generation})
			}
		}
		return err
	})
	if err != nil || len(targets) == 0 {
		return err
	}
	workloads, id := workloadService{Controller: c}, &pb.Change{RequestId: uuid.NewString()}
	if wanted == model.DesiredRunning {
		_, err = workloads.Start(ctx, connect.NewRequest(&pb.StartRequest{Change: id, Targets: targets}))
		return err
	}
	_, err = workloads.Stop(ctx, connect.NewRequest(&pb.StopRequest{Change: id, Targets: targets}))
	return err
}

// previewState returns the present stack of a preview.
func (c *Controller) previewState(ctx context.Context, name string) (present manifest.Stack, exists bool, err error) {
	err = c.store.Read(ctx, func(tx *store.Tx) error {
		stack, err := tx.Stack(name)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		node, err := tx.Node(stack.NodeID)
		if err != nil {
			return err
		}
		workloads, err := tx.Workloads(name)
		present, exists = manifestOf(stack, node, workloads), true
		return err
	})
	return present, exists, err
}

// savePreview writes only a change, because this runs every minute.
func (c *Controller) savePreview(ctx context.Context, preview store.Preview) error {
	changed := false
	err := c.store.Write(ctx, actorController, func(tx *store.Tx) error {
		saved, err := tx.Previews()
		if err != nil {
			return err
		}
		if changed = !slices.Contains(saved, preview); !changed {
			return nil
		}
		return tx.SavePreview(preview)
	})
	if changed {
		c.fleet.ring()
	}
	return err
}

func (s stackService) previewViews(tx *store.Tx, name string, facts clusterFacts) (views []*pb.Preview, parent string, err error) {
	saved, err := tx.Previews()
	if err != nil {
		return nil, "", err
	}
	for _, preview := range saved {
		if preview.Stack == name && preview.Revision != 0 {
			parent = preview.Parent
		}
		if preview.Parent != name {
			continue
		}
		workloads, err := tx.Workloads(preview.Stack)
		if err != nil {
			return nil, "", err
		}
		view := &pb.Preview{Stack: preview.Stack, PullRequest: int32(preview.Number), Title: preview.Title, Repository: preview.Repository, Closed: preview.Closed, Problem: preview.Problem}
		if len(workloads) == 0 && preview.Problem == "" {
			continue // a person removed it
		}
		for _, workload := range workloads {
			if route := workload.Intent.Route; route != nil && facts.router != nil {
				view.Url = cmp.Or(view.Url, routeURL(route.Host, facts.router.Information.RouterAddress))
			}
		}
		views = append(views, view)
	}
	return views, parent, nil
}

// textOf returns the message of an error for a person.
func textOf(problem error) string {
	if problem == nil {
		return ""
	}
	if public, ok := errors.AsType[*connect.Error](problem); ok {
		return public.Message()
	}
	return strings.TrimPrefix(problem.Error(), store.ErrInvalid.Error()+": ")
}
