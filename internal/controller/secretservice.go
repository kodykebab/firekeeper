package controller

import (
	"context"
	"regexp"
	"slices"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const maximumSecret = 64 << 10

var secretName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type secretService struct{ *Controller }

// Set saves a new version. The reply and the event name the secret but never its value.
func (s secretService) Set(ctx context.Context, request *connect.Request[pb.SetRequest]) (*connect.Response[pb.SetResponse], error) {
	name, value := request.Msg.GetName(), request.Msg.GetValue()
	if !secretName.MatchString(name) {
		return nil, invalid("the name of a secret has at most 63 lowercase letters, digits and hyphens")
	}
	if len(value) == 0 || len(value) > maximumSecret {
		return nil, invalid("the value of a secret has 1 byte to 64 KiB")
	}
	response := &pb.SetResponse{}
	// A plain hash of the request would let a reader of the database guess a short value.
	content := s.secrets.derive("secret", append([]byte(name+"\x00"), value...))
	err := s.changeWithContent(ctx, request.Msg, content, response, func(tx *store.Tx) (nodeIDs []string, err error) {
		response.Version, nodeIDs, err = s.saveSecret(tx, name, value)
		return nodeIDs, err
	})
	return connect.NewResponse(response), err
}

// saveSecret returns the new version and the nodes that use the secret.
func (c *Controller) saveSecret(tx *store.Tx, name string, value []byte) (version uint64, nodeIDs []string, err error) {
	if version, err = tx.SaveSecret(name, c.secrets.seal(name, value)); err != nil {
		return 0, nil, err
	}
	workloads, err := tx.Workloads("")
	if err != nil {
		return 0, nil, err
	}
	for _, workload := range workloads {
		if workload.Intent.UsesSecret(name) && !slices.Contains(nodeIDs, workload.NodeID) {
			nodeIDs = append(nodeIDs, workload.NodeID)
		}
	}
	return version, nodeIDs, tx.AddEvent(store.Event{Kind: "secret.set", Message: "the secret " + name + " has a new version"})
}

func (s secretService) List(ctx context.Context, _ *connect.Request[pb.SecretServiceListRequest]) (*connect.Response[pb.SecretServiceListResponse], error) {
	response := &pb.SecretServiceListResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		secrets, err := tx.Secrets()
		for _, secret := range secrets {
			response.Secrets = append(response.Secrets, &pb.Secret{Name: secret.Name, Version: secret.Version, UpdatedAt: wire.FromTime(secret.UpdatedAt)})
		}
		return err
	})
	return connect.NewResponse(response), err
}

func (s secretService) Remove(ctx context.Context, request *connect.Request[pb.SecretServiceRemoveRequest]) (*connect.Response[pb.SecretServiceRemoveResponse], error) {
	response := &pb.SecretServiceRemoveResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		if err := tx.RemoveSecret(request.Msg.GetName()); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "secret.removed", Message: "the secret " + request.Msg.GetName() + " was removed"})
	})
	return connect.NewResponse(response), err
}
