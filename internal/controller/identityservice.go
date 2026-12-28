package controller

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/wire"
)

type identityService struct {
	pbconnect.UnimplementedIdentityServiceHandler
	*Controller
}

// EnrollDevice uses up an invitation. The key of the caller becomes the key of the device.
func (s identityService) EnrollDevice(ctx context.Context, request *connect.Request[pb.EnrollDeviceRequest]) (*connect.Response[pb.EnrollDeviceResponse], error) {
	var device store.Device
	err := s.store.Write(ctx, actorController, func(tx *store.Tx) (err error) {
		device, err = enrollDevice(tx, request.Msg.GetSecret(), request.Msg.GetName(), peerKey(ctx))
		return err
	})
	return connect.NewResponse(&pb.EnrollDeviceResponse{DeviceId: device.ID, Approved: device.Approved}), err
}

func enrollDevice(tx *store.Tx, secret []byte, name string, key identity.PublicKey) (store.Device, error) {
	device, err := tx.EnrollDevice(secret, name, key)
	if err != nil {
		return device, err
	}
	return device, tx.AddEvent(store.Event{Kind: "device.enrolled", Message: device.Name + " used an invitation, fingerprint " + device.Key.Fingerprint()})
}

func (s identityService) WhoAmI(ctx context.Context, _ *connect.Request[pb.WhoAmIRequest]) (*connect.Response[pb.WhoAmIResponse], error) {
	authority, err := s.store.Authority(ctx)
	return connect.NewResponse(&pb.WhoAmIResponse{
		Device: deviceMessage(callerOf(ctx).Device), AuthorityId: authority.ID, ControllerVersion: Version,
	}), err
}

func deviceMessage(device store.Device) *pb.Device {
	message := &pb.Device{
		Id: device.ID, Name: device.Name, Approved: device.Approved, Fingerprint: device.Key.Fingerprint(), CreatedAt: wire.FromTime(device.CreatedAt),
	}
	for _, grant := range device.Grants {
		message.Grants = append(message.Grants, &pb.GrantEntry{Role: wire.Enum[pb.Role](pb.Role_value, "ROLE_", grant.Role), Node: grant.NodeID, Stack: grant.Stack})
	}
	return message
}

func role(message pb.Role) store.Role {
	for name, known := range map[store.Role]pb.Role{
		store.RoleViewer: pb.Role_ROLE_VIEWER, store.RoleOperator: pb.Role_ROLE_OPERATOR, store.RoleAdmin: pb.Role_ROLE_ADMIN,
	} {
		if message == known {
			return name
		}
	}
	return ""
}

func (s identityService) InviteDevice(ctx context.Context, request *connect.Request[pb.InviteDeviceRequest]) (*connect.Response[pb.InviteDeviceResponse], error) {
	token, text, err := s.inviteToken(ctx, request.Msg)
	if err != nil {
		return nil, err
	}
	tailnet, err := s.tailnet.Status(ctx)
	if err != nil {
		return nil, err
	}
	response := &pb.InviteDeviceResponse{}
	err = s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		granted := role(request.Msg.GetRole())
		if granted == "" {
			return nil, invalid("the role is missing")
		}
		expiresAt := time.Now().Add(identity.TokenLifetime)
		response.ExpiresAt = wire.FromTime(expiresAt)
		err := tx.SaveInvite(store.Invite{
			SecretHash: identity.SecretHash(token.Secret), Kind: store.InviteDevice, Role: granted,
			NeedsApproval: !request.Msg.GetWithoutApproval(), ExpiresAt: expiresAt,
		})
		if err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "device.invited", Message: "an invitation for a device with the role " + string(granted) + " was created"})
	})
	response.Token = text
	if tailnet.GetState() == pb.TailnetState_TAILNET_STATE_ONLINE {
		response.Link = joinLink(tailnet.GetHost(), token.Secret)
	}
	return connect.NewResponse(response), err
}

func (s identityService) List(ctx context.Context, _ *connect.Request[pb.IdentityServiceListRequest]) (*connect.Response[pb.IdentityServiceListResponse], error) {
	response := &pb.IdentityServiceListResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		devices, err := tx.Devices()
		for _, device := range devices {
			response.Devices = append(response.Devices, deviceMessage(device))
		}
		return err
	})
	return connect.NewResponse(response), err
}

// changeDevice runs one change of a device and saves an event about it.
func (s identityService) changeDevice(ctx context.Context, request changeRequest, reply proto.Message, message string, operation func(*store.Tx) error) error {
	return s.change(ctx, request, reply, func(tx *store.Tx) ([]string, error) {
		if err := operation(tx); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "device.changed", Message: message})
	})
}

func (s identityService) Approve(ctx context.Context, request *connect.Request[pb.IdentityServiceApproveRequest]) (*connect.Response[pb.IdentityServiceApproveResponse], error) {
	response := &pb.IdentityServiceApproveResponse{}
	err := s.changeDevice(ctx, request.Msg, response, "approved the device "+request.Msg.GetId(), func(tx *store.Tx) error {
		return tx.ApproveDevice(request.Msg.GetId(), request.Msg.GetFingerprint())
	})
	return connect.NewResponse(response), err
}

func (s identityService) Revoke(ctx context.Context, request *connect.Request[pb.RevokeRequest]) (*connect.Response[pb.RevokeResponse], error) {
	response := &pb.RevokeResponse{}
	err := s.changeDevice(ctx, request.Msg, response, "revoked the device "+request.Msg.GetId(), func(tx *store.Tx) error {
		return tx.RemoveDevice(request.Msg.GetId())
	})
	return connect.NewResponse(response), err
}

// grant converts a grant. Its node may be a name.
func grant(tx *store.Tx, message *pb.GrantEntry) (store.Grant, error) {
	result := store.Grant{Role: role(message.GetRole()), NodeID: message.GetNode(), Stack: message.GetStack()}
	if result.NodeID == "" {
		return result, nil
	}
	node, err := tx.Node(result.NodeID)
	if errors.Is(err, store.ErrNotFound) {
		return result, nil // a grant of a removed node can still be revoked
	}
	result.NodeID = node.ID
	return result, err
}

func (s identityService) Grant(ctx context.Context, request *connect.Request[pb.GrantRequest]) (*connect.Response[pb.GrantResponse], error) {
	response := &pb.GrantResponse{}
	err := s.changeDevice(ctx, request.Msg, response, "gave a role to the device "+request.Msg.GetDeviceId(), func(tx *store.Tx) error {
		wanted, err := grant(tx, request.Msg.GetGrant())
		if err != nil {
			return err
		}
		return tx.AddGrant(request.Msg.GetDeviceId(), wanted)
	})
	return connect.NewResponse(response), err
}

func (s identityService) RevokeGrant(ctx context.Context, request *connect.Request[pb.RevokeGrantRequest]) (*connect.Response[pb.RevokeGrantResponse], error) {
	response := &pb.RevokeGrantResponse{}
	err := s.changeDevice(ctx, request.Msg, response, "took a role from the device "+request.Msg.GetDeviceId(), func(tx *store.Tx) error {
		wanted, err := grant(tx, request.Msg.GetGrant())
		if err != nil {
			return err
		}
		return errors.Join(tx.RemoveGrant(request.Msg.GetDeviceId(), wanted), tx.CheckAdmin())
	})
	return connect.NewResponse(response), err
}
