package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// reviewTakeovers uses one node's sorted inventory, including unavailable observed members.
func reviewTakeovers(views []*pb.Discovered, atLimit bool) {
	type project struct{ runtime, name string }
	groups := map[project][]*pb.Discovered{}
	for _, view := range views {
		if view.TakeoverProblem == "" {
			view.TakeoverVersion = takeoverVersion("container", []*pb.Discovered{view})
		}
		if view.ComposeProject != "" {
			key := project{view.Runtime, view.ComposeProject}
			groups[key] = append(groups[key], view)
		}
	}
	for _, group := range groups {
		problem := projectProblem(group, atLimit)
		version := ""
		if problem == "" {
			version = takeoverVersion("project", group)
		}
		for _, view := range group {
			view.ProjectProblem, view.ProjectVersion = problem, version
		}
	}
}

func projectProblem(group []*pb.Discovered, atLimit bool) string {
	if atLimit {
		return "the inventory reached its limit and may omit containers"
	}
	services := map[string]bool{}
	for _, view := range group {
		if view.TakeoverProblem != "" {
			return view.Name + ": " + view.TakeoverProblem
		}
		if view.ComposeService == "" {
			return view.Name + " has incomplete Compose metadata. Check the labels and agent version"
		}
		services[view.ComposeService] = true
	}
	for _, view := range group {
		for _, dependency := range view.DependsOn {
			if !services[dependency] {
				return view.Name + " needs " + dependency + ", which is missing from this project"
			}
		}
	}
	return ""
}

// A discovery ID survives replacement. Bind review to the instances and settings used by the draft.
func takeoverVersion(scope string, views []*pb.Discovered) string {
	hash := sha256.New()
	for _, view := range views {
		fmt.Fprintf(hash, "%q %q %q %q %q %q %q %q %d\n", view.Id, view.Node, view.Runtime, view.RuntimeId, view.ComposeProject, view.ComposeService, view.DependsOn, view.RestartPolicy, view.State)
	}
	return scope + "-" + hex.EncodeToString(hash.Sum(nil))
}

func reviewedContainers(views []*pb.Discovered, version string) []*pb.Discovered {
	var members []*pb.Discovered
	for _, view := range views {
		if version != "" && (view.TakeoverVersion == version || view.ProjectVersion == version) {
			members = append(members, view)
		}
	}
	return members
}

// checkReview runs inside the existing plan or apply transaction, after authorization.
func (c *Controller) checkReview(ctx context.Context, tx *store.Tx, plan stackPlan, version string, count int) error {
	if version == "" {
		return nil
	}
	if count != 1 {
		return invalid("a takeover review covers one stack")
	}
	if err := callerOf(ctx).require(store.RoleAdmin, plan.node.ID, ""); err != nil {
		return err
	}
	found, fresh := c.inventoryOf(plan.node.ID)
	views, err := found.discoveredView(tx, plan.node, fresh, true)
	if err != nil {
		return err
	}
	members := reviewedContainers(views, version)
	policies := map[string]string{}
	for _, change := range plan.changes {
		if change.takesOver() {
			policies[takeoverID(change.intent)] = change.intent.Container.Existing.RestartPolicy
		}
	}
	if len(members) == 0 || len(members) != len(policies) {
		return invalid("the selection changed or is unavailable. Review the discovered containers again")
	}
	for _, member := range members {
		if policy, ok := policies[member.RuntimeId]; !ok || policy != member.RestartPolicy {
			return invalid("the manifest no longer matches the reviewed containers and restart policies")
		}
		delete(policies, member.RuntimeId)
	}
	return nil
}
