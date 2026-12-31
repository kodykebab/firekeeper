package controller

import (
	"context"
	"errors"
	"maps"
	"slices"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/catalog"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

type catalogService struct{ *Controller }

func (s catalogService) List(context.Context, *connect.Request[pb.CatalogServiceListRequest]) (*connect.Response[pb.CatalogServiceListResponse], error) {
	apps, err := s.apps()
	if err != nil {
		return nil, err
	}
	response := &pb.CatalogServiceListResponse{}
	for _, app := range apps {
		stack, err := app.Draft(app.Name, app.Name, "")
		message := &pb.App{
			Name: app.ID(), Catalog: app.Catalog, Title: app.Title, Description: app.Description, Homepage: app.Homepage, Version: app.Version, Notes: app.Notes,
			HasPage: app.Page != nil, NeedsHost: errors.Is(err, catalog.ErrNoHost),
		}
		if message.NeedsHost {
			stack, err = app.Draft(app.Name, app.Name, app.Name+".local")
		}
		if err != nil {
			return nil, err
		}
		if app.Catalog == "" {
			listing := app.Listing()
			message.Category = listing.Category
			message.Companions = listing.Companions
			message.Architectures = []string{"amd64", "arm64"}
		}
		for _, volume := range stack.Volumes {
			message.Volumes = append(message.Volumes, volume.Name)
		}
		limited := true
		for _, workload := range stack.Workloads {
			container := workload.Intent.Container
			message.Images = append(message.Images, container.Image)
			message.MemoryBytes += container.MemoryBytes
			message.CpuLimit += container.CPUs
			limited = limited && container.CPUs > 0
		}
		if !limited {
			message.CpuLimit = 0
		}
		message.Rights = catalog.Rights(stack)
		response.Apps = append(response.Apps, message)
	}
	return connect.NewResponse(response), nil
}

// Draft adds the app to a new or an existing stack.
func (s catalogService) Draft(ctx context.Context, request *connect.Request[pb.CatalogServiceDraftRequest]) (*connect.Response[pb.CatalogServiceDraftResponse], error) {
	wanted := request.Msg
	apps, err := s.apps()
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(apps, func(app catalog.App) bool { return app.ID() == wanted.GetApp() })
	if index < 0 {
		return nil, invalid("the catalog has no app %q", wanted.GetApp())
	}
	app := apps[index]
	name := wanted.GetStack()
	if name == "" {
		name = app.Name
	}
	response := &pb.CatalogServiceDraftResponse{Notes: app.Notes}
	err = s.store.Read(ctx, func(tx *store.Tx) error {
		stack, node, workloads, err := s.appHome(ctx, tx, name, wanted.GetNode())
		if err != nil {
			return err
		}
		draft, err := app.Draft(name, node.Name, wanted.GetHost())
		if err != nil {
			return invalid("%s: %v", app.Title, err)
		}
		missing, existing, err := secretsOf(tx, draft)
		if err != nil {
			return err
		}
		response.MissingSecrets, response.Rights = missing, catalog.Rights(draft)
		if app.Catalog != "" {
			response.ExistingSecrets = existing
		}
		stack.Backup = withDumps(stack.Backup, *draft.Backup, wanted.GetBackupTarget())
		stack.Volumes = append(stack.Volumes, draft.Volumes...)
		for _, workload := range draft.Workloads {
			if slices.ContainsFunc(workloads, func(other store.Workload) bool { return other.Intent.Name == workload.Intent.Name }) {
				return invalid("the stack %s already has the workload %s. Choose another name for the stack", name, workload.Intent.Name)
			}
			workloads = append(workloads, store.Workload{Intent: workload.Intent})
		}
		response.Manifest, err = exportStack(stack, node, workloads)
		return err
	})
	return connect.NewResponse(response), err
}

// appHome returns the stack that gets the app, which can be new.
func (s catalogService) appHome(ctx context.Context, tx *store.Tx, name, nodeName string) (stack store.Stack, node store.Node, workloads []store.Workload, err error) {
	stack, node, workloads, err = s.stack(ctx, tx, name, store.RoleAdmin)
	if err == nil {
		if nodeName != "" && nodeName != node.Name {
			err = invalid("the stack %s runs on %s. Choose another name for the stack", name, node.Name)
		}
		return stack, node, workloads, err
	}
	if !errors.Is(err, store.ErrNotFound) {
		return stack, node, nil, err
	}
	if nodeName == "" {
		return store.Stack{Name: name}, node, nil, nil // the plan chooses the node
	}
	if node, err = tx.Node(nodeName); errors.Is(err, store.ErrNotFound) {
		return stack, node, nil, invalid("the node %q does not exist", nodeName)
	}
	if err != nil {
		return stack, node, nil, err
	}
	return store.Stack{Name: name, NodeID: node.ID}, node, nil, callerOf(ctx).require(store.RoleAdmin, node.ID, name)
}

// withDumps adds the dumps of an app to the backups of a stack. A stack without backups needs a target for them.
func withDumps(saved *model.BackupPolicy, app model.BackupPolicy, target string) *model.BackupPolicy {
	if saved == nil && target == "" {
		return nil
	}
	merged := app
	if saved != nil {
		merged = *saved
		merged.Dumps = map[string][]string{}
		maps.Copy(merged.Dumps, saved.Dumps)
		maps.Copy(merged.Dumps, app.Dumps)
	}
	if target != "" {
		merged.Target = target
	}
	return &merged
}

// secretsOf returns the secrets that a stack needs.
func secretsOf(tx *store.Tx, stack manifest.Stack) (missing, existing []string, err error) {
	secrets, err := tx.Secrets()
	if err != nil {
		return nil, nil, err
	}
	for _, workload := range stack.Workloads {
		for _, name := range workload.Intent.SecretNames() {
			if slices.ContainsFunc(secrets, func(secret store.Secret) bool { return secret.Name == name }) {
				existing = append(existing, name)
			} else {
				missing = append(missing, name)
			}
		}
	}
	slices.Sort(missing)
	slices.Sort(existing)
	return slices.Compact(missing), slices.Compact(existing), nil
}
