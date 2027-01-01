package controller

import (
	"context"
	"errors"
	"path"
	"slices"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/compose"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

type stackService struct{ *Controller }

func (s stackService) Plan(ctx context.Context, request *connect.Request[pb.PlanRequest]) (*connect.Response[pb.PlanResponse], error) {
	stacks, err := parseManifest(request.Msg.GetManifest())
	if err != nil {
		return nil, err
	}
	response := &pb.PlanResponse{TakeoverVersion: request.Msg.GetTakeoverVersion()}
	// Each stack counts for the next one, as in an apply.
	err = s.store.Try(ctx, func(tx *store.Tx) error {
		if err := s.addDatabases(ctx, tx, stacks, request.Msg.GetDatabases()); err != nil {
			return err
		}
		for _, stack := range stacks {
			plan, err := s.planStack(ctx, tx, stack, request.Msg.GetPull())
			if err != nil {
				return err
			}
			if err := callerOf(ctx).require(store.RoleViewer, plan.node.ID, plan.name); err != nil {
				return err
			}
			if err := s.checkReview(ctx, tx, plan, request.Msg.GetTakeoverVersion(), len(stacks)); err != nil {
				return err
			}
			response.Stacks = append(response.Stacks, plan.message())
			if _, err := plan.save(tx); err != nil {
				return err
			}
		}
		return nil
	})
	return connect.NewResponse(response), err
}

func (s stackService) Apply(ctx context.Context, request *connect.Request[pb.ApplyRequest]) (*connect.Response[pb.ApplyResponse], error) {
	stacks, err := parseManifest(request.Msg.GetManifest())
	if err != nil {
		return nil, err
	}
	response := &pb.ApplyResponse{}
	everyNode, newSource := false, false
	err = s.change(ctx, request.Msg, response, func(tx *store.Tx) (nodeIDs []string, err error) {
		if err := s.addDatabases(ctx, tx, stacks, request.Msg.GetDatabases()); err != nil {
			return nil, err
		}
		for _, stack := range stacks {
			if stack.Node == "" {
				stack.Node = request.Msg.GetNodes()[stack.Name]
			}
			plan, err := s.planStack(ctx, tx, stack, request.Msg.GetPull())
			if err != nil {
				return nil, err
			}
			if err := s.allowApply(ctx, tx, plan); err != nil {
				return nil, err
			}
			if err := s.checkReview(ctx, tx, plan, request.Msg.GetTakeoverVersion(), len(stacks)); err != nil {
				return nil, err
			}
			if plan.revision != request.Msg.GetRevisions()[plan.name] {
				return nil, store.ErrVersion
			}
			jobs, err := plan.save(tx)
			if err != nil {
				return nil, err
			}
			everyNode = everyNode || plan.linksChanged || plan.backupChanged
			newSource = newSource || plan.previewsChanged || slices.ContainsFunc(plan.changes, plannedChange.changesRepository)
			if plan.backupChanged {
				if plan.backup != nil {
					if err := s.addBackupRepository(tx, plan.name, plan.backup.Target); err != nil {
						return nil, err
					}
				}
			}
			response.JobIds = append(response.JobIds, jobs...)
			if len(jobs) > 0 && !slices.Contains(nodeIDs, plan.node.ID) {
				nodeIDs = append(nodeIDs, plan.node.ID)
				if !s.fleet.node(plan.node.ID).online() {
					response.OfflineNodes = append(response.OfflineNodes, plan.node.Name)
				}
			}
		}
		return nodeIDs, nil
	})
	if newSource {
		s.commits.lookNow()
	}
	if err == nil && everyNode {
		s.fleet.allIntentsChanged() // the node with the backup target or the target of a link must know it too
	}
	return connect.NewResponse(response), err
}

// allowApply needs rights on the node for a new stack, because the stack chooses its directories.
func (s stackService) allowApply(ctx context.Context, tx *store.Tx, plan stackPlan) error {
	stack := plan.name
	// A person with rights on one stack must not reach the other containers of the node.
	if plan.revision == 0 || plan.previewsChanged && plan.previews > 0 || slices.ContainsFunc(plan.changes, plannedChange.takesOver) {
		stack = ""
	}
	if err := callerOf(ctx).require(store.RoleAdmin, plan.node.ID, stack); err != nil {
		return err
	}
	if plan.linksChanged {
		if err := plan.allowLinks(ctx, tx); err != nil {
			return err
		}
	}
	// The token of the cluster can read more repositories than the caller.
	if slices.ContainsFunc(plan.changes, plannedChange.changesRepository) && !callerOf(ctx).can(store.RoleAdmin, "", "") {
		return connect.NewError(connect.CodePermissionDenied, errors.New("only an admin of the cluster can choose a repository on GitHub"))
	}
	if plan.replaceableChanged && plan.replaceable && !callerOf(ctx).can(store.RoleAdmin, "", "") {
		return connect.NewError(connect.CodePermissionDenied, errors.New("only an admin of the cluster can set replace_on_unreachable, because the stack can then run on every node"))
	}
	return s.checkHold(plan.node)
}

// checkHold refuses changes while the agent and the controller disagree about history.
func (c *Controller) checkHold(node store.Node) error {
	if node.Epoch < c.epoch || slices.Contains(c.fleet.node(node.ID).reasons, string(model.ReasonRecoveryHold)) {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("the node "+node.Name+" has a recovery hold. Run: fk node recover "+node.Name))
	}
	return nil
}

func (s stackService) Remove(ctx context.Context, request *connect.Request[pb.RemoveRequest]) (*connect.Response[pb.RemoveResponse], error) {
	response := &pb.RemoveResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		stack, node, workloads, err := s.stack(ctx, tx, request.Msg.GetStack(), store.RoleAdmin)
		if err != nil {
			return nil, err
		}
		if err := s.checkHold(node); err != nil {
			return nil, err
		}
		if err := tx.TouchStack(stack.Name, request.Msg.GetRevision()); err != nil {
			return nil, err
		}
		found, removal := false, "removal requested, volume data stays"
		if slices.ContainsFunc(stack.Volumes, func(volume model.Volume) bool { return volume.Preview }) {
			removal = "removal requested. The volumes of the preview go with its last workload"
		}
		for _, workload := range workloads {
			intent := workload.Intent
			if request.Msg.GetWorkload() != "" && intent.Name != request.Msg.GetWorkload() {
				continue
			}
			found = true
			if intent.Desired == model.DesiredRemoved {
				continue
			}
			intent.NextGeneration()
			intent.Desired, intent.ForceStop, intent.ResolveOperation = model.DesiredRemoved, false, ""
			job, err := tx.SaveIntent(intent, "remove")
			if err != nil {
				return nil, err
			}
			response.JobIds = append(response.JobIds, job)
			if err := tx.AddEvent(store.Event{Kind: "workload.remove", Node: node.Name, Stack: stack.Name, Workload: intent.Name, Message: removal}); err != nil {
				return nil, err
			}
		}
		if !found {
			return nil, store.ErrNotFound
		}
		return []string{node.ID}, nil
	})
	return connect.NewResponse(response), err
}

// stack loads a stack that the caller may use with the role.
func (c *Controller) stack(ctx context.Context, tx *store.Tx, name string, role store.Role) (store.Stack, store.Node, []store.Workload, error) {
	stack, err := tx.Stack(name)
	if err != nil {
		// A caller with rights on one stack must not learn which others exist.
		if denied := callerOf(ctx).require(role, "", ""); denied != nil && errors.Is(err, store.ErrNotFound) {
			return stack, store.Node{}, nil, denied
		}
		return stack, store.Node{}, nil, err
	}
	if err := callerOf(ctx).require(role, stack.NodeID, stack.Name); err != nil {
		return stack, store.Node{}, nil, err
	}
	if role != store.RoleViewer {
		if err := checkProcedures(tx, stack.Name); err != nil {
			return stack, store.Node{}, nil, err
		}
	}
	node, err := tx.Node(stack.NodeID)
	if err != nil {
		return stack, node, nil, err
	}
	workloads, err := tx.Workloads(name)
	return stack, node, workloads, err
}

func (s stackService) view(ctx context.Context, tx *store.Tx, name string) (*pb.Stack, error) {
	stack, node, workloads, err := s.stack(ctx, tx, name, store.RoleViewer)
	if err != nil {
		return nil, err
	}
	facts, err := s.readClusterFacts(tx)
	if err != nil {
		return nil, err
	}
	view := &pb.Stack{Name: stack.Name, Node: node.Name, Revision: stack.Revision, MaximumPreviews: int32(stack.Previews), ReplaceOnUnreachable: stack.ReplaceOnUnreachable}
	if problem, found := s.commits.previewProblems.Load(name); found && stack.Previews > 0 {
		view.PreviewsProblem = problem.(string)
	}
	for _, volume := range stack.Volumes {
		view.Volumes = append(view.Volumes, &pb.Volume{Name: volume.Name, Directory: volume.Directory, FilesystemUuid: volume.FilesystemUUID, Existing: volume.Existing, Preview: volume.Preview})
	}
	for _, workload := range workloads {
		view.Workloads = append(view.Workloads, s.workloadView(node, workload, facts))
	}
	if view.Links, err = linkViews(tx, stack.Links); err != nil {
		return nil, err
	}
	if view.Previews, view.PreviewOf, err = s.previewViews(tx, name, facts); err != nil {
		return nil, err
	}
	if view.Conversion, err = s.conversionView(tx, stack, workloads); err != nil {
		return nil, err
	}
	view.Move, err = moveView(tx, name)
	return view, err
}

func (s stackService) Get(ctx context.Context, request *connect.Request[pb.StackServiceGetRequest]) (*connect.Response[pb.StackServiceGetResponse], error) {
	response := &pb.StackServiceGetResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
		response.Stack, err = s.view(ctx, tx, request.Msg.GetName())
		return err
	})
	return connect.NewResponse(response), err
}

func (s stackService) List(ctx context.Context, _ *connect.Request[pb.StackServiceListRequest]) (*connect.Response[pb.StackServiceListResponse], error) {
	response := &pb.StackServiceListResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		names, err := tx.StackNames()
		if err != nil {
			return err
		}
		for _, name := range names {
			view, err := s.view(ctx, tx, name)
			if connect.CodeOf(err) == connect.CodePermissionDenied {
				continue
			}
			if err != nil {
				return err
			}
			response.Stacks = append(response.Stacks, view)
		}
		return nil
	})
	return connect.NewResponse(response), err
}

func (s stackService) DraftImport(_ context.Context, request *connect.Request[pb.DraftImportRequest]) (*connect.Response[pb.DraftImportResponse], error) {
	options := compose.Options{Node: request.Msg.GetNode(), Name: request.Msg.GetStack(), DotEnv: request.Msg.GetVariables()}
	if name := request.Msg.GetRepository(); name != "" {
		options.Repository = &model.Repository{Name: name, Branch: request.Msg.GetBranch(), Directory: request.Msg.GetDirectory()}
		options.Directory = path.Base(name)
	}
	draft, err := compose.Convert([]byte(request.Msg.GetCompose()), options)
	if err != nil {
		return nil, invalid("the compose file: %v", err)
	}
	return connect.NewResponse(&pb.DraftImportResponse{Manifest: draft.Manifest, Notes: draft.Notes, Secrets: draft.Secrets}), nil
}

func (s stackService) Export(ctx context.Context, request *connect.Request[pb.ExportRequest]) (*connect.Response[pb.ExportResponse], error) {
	response := &pb.ExportResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		stack, node, workloads, err := s.stack(ctx, tx, request.Msg.GetName(), store.RoleViewer)
		if err != nil {
			return err
		}
		response.Manifest, err = exportStack(stack, node, workloads)
		return err
	})
	return connect.NewResponse(response), err
}
