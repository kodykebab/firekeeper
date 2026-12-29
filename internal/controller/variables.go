package controller

import (
	"context"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/kodykebab/firekeeper/internal/compose"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// maximumVariables limits one change. A single value has the limit of a secret.
const maximumVariables = 256

func (s workloadService) ListVariables(ctx context.Context, request *connect.Request[pb.ListVariablesRequest]) (*connect.Response[pb.ListVariablesResponse], error) {
	response := &pb.ListVariablesResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		workload, _, err := s.workload(ctx, tx, request.Msg.GetWorkloadId(), store.RoleViewer)
		if err != nil {
			return err
		}
		if response.Locked, err = variablesLocked(tx, workload.Intent); err != nil || workload.Intent.Container == nil {
			return err
		}
		others, err := tx.Workloads("")
		if err != nil {
			return err
		}
		environment := workload.Intent.Container.Environment
		for _, name := range slices.Sorted(maps.Keys(environment)) {
			variable := &pb.Variable{Name: name, Value: environment[name].Text, Secret: environment[name].Secret}
			for _, other := range others {
				if variable.Secret != "" && other.Intent.WorkloadID != workload.Intent.WorkloadID && other.Intent.UsesSecret(variable.Secret) &&
					callerOf(ctx).can(store.RoleViewer, other.NodeID, other.Intent.Stack) {
					variable.SecretUsers = append(variable.SecretUsers, other.Intent.Stack+"/"+other.Intent.Name)
				}
			}
			response.Variables = append(response.Variables, variable)
		}
		return nil
	})
	return connect.NewResponse(response), err
}

// variablesLocked returns why nobody can change the variables of the workload here, or "".
func variablesLocked(tx *store.Tx, intent model.Intent) (string, error) {
	switch {
	case intent.IsVM():
		return "a VM has no variables", nil
	case intent.TakesOver():
		return "an existing container keeps its own settings", nil
	case intent.Desired == model.DesiredRemoved:
		return "the workload is being removed", nil
	}
	parent, err := previewParent(tx, intent.Stack)
	if err != nil || parent == "" {
		return "", err
	}
	return "a preview gets its variables from the stack " + parent, nil
}

// previewParent returns the stack that this one is a preview of, or "".
func previewParent(tx *store.Tx, stack string) (string, error) {
	previews, err := tx.Previews()
	index := slices.IndexFunc(previews, func(preview store.Preview) bool { return preview.Stack == stack })
	if index < 0 {
		return "", err
	}
	return previews[index].Parent, nil
}

// SetVariables saves all changes and their secrets together, so the workload never runs with a part of them.
func (s workloadService) SetVariables(ctx context.Context, request *connect.Request[pb.SetVariablesRequest]) (*connect.Response[pb.SetVariablesResponse], error) {
	changes := request.Msg.GetChanges()
	if err := checkVariables(changes); err != nil {
		return nil, err
	}
	content, err := proto.MarshalOptions{Deterministic: true}.Marshal(request.Msg)
	if err != nil {
		return nil, err
	}
	response := &pb.SetVariablesResponse{}
	// A plain hash of the request would let a reader of the database guess a short secret.
	err = s.changeWithContent(ctx, request.Msg, s.secrets.derive("variables", content), response, func(tx *store.Tx) ([]string, error) {
		workload, node, err := s.workload(ctx, tx, request.Msg.GetTarget().GetWorkloadId(), store.RoleAdmin)
		if err != nil {
			return nil, err
		}
		if locked, err := variablesLocked(tx, workload.Intent); err != nil {
			return nil, err
		} else if locked != "" {
			return nil, invalid("%s", locked)
		}
		var nodeIDs []string
		job, err := s.changeWorkload(tx, node, workload.Intent, request.Msg.GetTarget().GetExpectedGeneration(), workloadChange{
			kind: "change of variables", edit: func(intent *model.Intent) (changed bool, err error) {
				changed, nodeIDs, err = s.editVariables(ctx, tx, intent, changes)
				return changed, err
			},
		})
		if err != nil || job == "" {
			return nil, err
		}
		response.JobIds = []string{job}
		stack, err := tx.Stack(workload.Intent.Stack)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(nodeIDs, node.ID) {
			nodeIDs = append(nodeIDs, node.ID)
		}
		return nodeIDs, tx.TouchStack(stack.Name, stack.Revision)
	})
	return connect.NewResponse(response), err
}

func checkVariables(changes []*pb.VariableChange) error {
	if len(changes) == 0 || len(changes) > maximumVariables {
		return invalid("the request needs 1 to %d variables", maximumVariables)
	}
	seen := map[string]bool{}
	for _, change := range changes {
		name := change.GetName()
		secret, isSecret := change.GetTo().(*pb.VariableChange_SecretValue)
		switch {
		case !model.IsVariable(name):
			return invalid("%q is not a valid name of a variable", name)
		case seen[name]:
			return invalid("the variable %s is in the request twice", name)
		case change.GetTo() == nil || !change.GetRemove() && isRemoval(change):
			return invalid("the variable %s needs a value or a removal", name)
		case isSecret && len(secret.SecretValue) == 0:
			return invalid("the secret %s needs a value", name)
		case len(change.GetValue()) > maximumSecret || len(change.GetSecretValue()) > maximumSecret:
			return invalid("the value of %s is larger than 64 KiB", name)
		case strings.Contains(change.GetValue(), "\x00") || slices.Contains(change.GetSecretValue(), 0):
			return invalid("the value of %s has a zero byte", name)
		}
		seen[name] = true
	}
	return nil
}

func isRemoval(change *pb.VariableChange) bool {
	_, removal := change.GetTo().(*pb.VariableChange_Remove)
	return removal
}

// editVariables returns the nodes that need a new secret.
func (c *Controller) editVariables(ctx context.Context, tx *store.Tx, intent *model.Intent, changes []*pb.VariableChange) (changed bool, nodeIDs []string, err error) {
	container := *intent.Container
	container.Environment = maps.Clone(container.Environment)
	if container.Environment == nil {
		container.Environment = map[string]model.Value{}
	}
	for _, change := range changes {
		name := change.GetName()
		switch to := change.GetTo().(type) {
		case *pb.VariableChange_Remove:
			delete(container.Environment, name)
		case *pb.VariableChange_Value:
			container.Environment[name] = model.Value{Text: to.Value}
		case *pb.VariableChange_SecretValue:
			if err := callerOf(ctx).require(store.RoleAdmin, "", ""); err != nil {
				return false, nil, err
			}
			reference := container.Environment[name].Secret
			if reference == "" {
				if reference, err = freeSecret(tx, *intent, name); err != nil {
					return false, nil, err
				}
			}
			_, users, err := c.saveSecret(tx, reference, to.SecretValue)
			if err != nil {
				return false, nil, err
			}
			nodeIDs = append(nodeIDs, users...)
			container.Environment[name], changed = model.Value{Secret: reference}, true
		}
	}
	changed = changed || !maps.Equal(container.Environment, intent.Container.Environment)
	intent.Container = &container
	slices.Sort(nodeIDs)
	return changed, slices.Compact(nodeIDs), nil
}

// freeSecret returns the name for the secret of a variable that has none yet.
func freeSecret(tx *store.Tx, intent model.Intent, variable string) (string, error) {
	secrets, err := tx.Secrets()
	return compose.FreeName(compose.SecretName(intent.Stack, intent.Name, variable), compose.MaximumSecretName, func(name string) bool {
		return slices.ContainsFunc(secrets, func(secret store.Secret) bool { return secret.Name == name })
	}), err
}

func (s workloadService) DraftVariables(_ context.Context, request *connect.Request[pb.DraftVariablesRequest]) (*connect.Response[pb.DraftVariablesResponse], error) {
	values, missing, err := compose.ReadVariables(request.Msg.GetDotEnv())
	if err != nil {
		return nil, invalid("%v", err)
	}
	response := &pb.DraftVariablesResponse{}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		response.Variables = append(response.Variables, &pb.DraftVariable{Name: name, Value: values[name], IsSecret: compose.IsSecret(name, values[name])})
	}
	if len(missing) > 0 {
		response.Warnings = []string{"these references have no value in the text, so they are empty: $" + strings.Join(missing, ", $") + ". Put a value in single quotes to keep its dollar sign"}
	}
	return connect.NewResponse(response), nil
}
