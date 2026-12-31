package controller

import (
	"context"
	"errors"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

func registryWorkload(intent model.Intent) bool {
	return intent.Desired != model.DesiredRemoved && intent.Container != nil && intent.Container.Build == nil && intent.Container.Existing == nil
}

func registryImage(intent model.Intent, check store.ImageCheck) *pb.RegistryImage {
	return &pb.RegistryImage{Stack: intent.Stack, Workload: intent.Name, Current: check.Current, Architecture: check.Architecture, Candidate: check.Candidate, CheckedAt: wire.FromTime(check.CheckedAt), Problem: check.Problem, Major: check.Major, Releases: check.Releases}
}

func registryImages(tx *store.Tx, stack store.Stack) ([]*pb.RegistryImage, error) {
	node, err := tx.Node(stack.NodeID)
	if err != nil {
		return nil, err
	}
	workloads, err := tx.Workloads(stack.Name)
	if err != nil {
		return nil, err
	}
	var images []*pb.RegistryImage
	for _, w := range workloads {
		i := w.Intent
		if !registryWorkload(i) {
			continue
		}
		check, err := tx.ImageCheck(i.WorkloadID, i.Container.Image, node.Information.Architecture)
		if err != nil {
			return nil, err
		}
		images = append(images, registryImage(i, check))
	}
	return images, nil
}

func (s catalogService) CheckImage(ctx context.Context, request *connect.Request[pb.CheckImageRequest]) (*connect.Response[pb.CheckImageResponse], error) {
	r := request.Msg
	var intent model.Intent
	var checked store.ImageCheck
	load := func(tx *store.Tx) error {
		_, node, workloads, err := s.stack(ctx, tx, r.Stack, store.RoleAdmin)
		if err != nil {
			return err
		}
		previews, err := tx.Previews()
		if err != nil {
			return err
		}
		if slices.ContainsFunc(previews, func(p store.Preview) bool { return p.Stack == r.Stack }) {
			return invalid("previews follow their repository")
		}
		for _, w := range workloads {
			i := w.Intent
			if i.Name != r.Workload || !registryWorkload(i) || i.Container.Image != r.Current {
				continue
			}
			if node.Information.Architecture == "" {
				return invalid("wait for the agent to report its architecture")
			}
			current, err := tx.ImageCheck(i.WorkloadID, r.Current, node.Information.Architecture)
			if err != nil {
				return err
			}
			if intent.WorkloadID != "" && (i.WorkloadID != intent.WorkloadID || current != checked) {
				return invalid("the image or check changed. Refresh before continuing")
			}
			intent, checked = i, current
			return nil
		}
		return invalid("select an installed registry image and refresh the list")
	}
	if err := s.store.Read(ctx, load); err != nil {
		return nil, err
	}
	result := store.ImageCheck{Current: r.Current, Architecture: checked.Architecture}
	registry, err := publicRegistry(r.Current)
	if err == nil {
		select {
		case s.imageChecks <- struct{}{}:
			defer func() { <-s.imageChecks }()
		default:
			return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("four registry checks are already running. Try again shortly"))
		}
		if s.configuration.CatalogClient != nil {
			registry.client.Transport = s.configuration.CatalogClient.Transport
		}
		err = registry.check(ctx, &result)
	}
	if err != nil {
		result.Problem = err.Error()
	}
	result.CheckedAt = time.Now().UTC()
	response := &pb.CheckImageResponse{}
	err = s.change(ctx, r, response, func(tx *store.Tx) ([]string, error) {
		if err := load(tx); err != nil {
			return nil, err
		}
		response.Image = registryImage(intent, result)
		if err := tx.SaveImageCheck(intent.WorkloadID, result); err != nil {
			return nil, err
		}
		if result.Candidate != "" && result.Candidate != checked.Candidate {
			return nil, recordUpdate(tx, store.Event{Kind: "app.available", Stack: r.Stack, Message: "A newer image is available for " + r.Workload + ". Review it in Updates."}, "Update available")
		}
		return nil, nil
	})
	return connect.NewResponse(response), err
}
