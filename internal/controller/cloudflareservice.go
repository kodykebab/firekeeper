package controller

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/cloudflare"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

type cloudflareService struct{ *Controller }

func (s cloudflareService) Get(context.Context, *connect.Request[pb.CloudflareServiceGetRequest]) (*connect.Response[pb.CloudflareServiceGetResponse], error) {
	return connect.NewResponse(&pb.CloudflareServiceGetResponse{Cloudflare: s.publicNames.status.Load()}), nil
}

// Connect may run twice without harm, so it needs no request record. The same holds for Disconnect.
func (s cloudflareService) Connect(ctx context.Context, request *connect.Request[pb.CloudflareServiceConnectRequest]) (*connect.Response[pb.CloudflareServiceConnectResponse], error) {
	key := strings.TrimSpace(request.Msg.GetApiKey())
	if key == "" || len(key) > 1024 || strings.ContainsFunc(key, func(letter rune) bool { return letter <= ' ' || letter > '~' }) {
		return nil, invalid("this is not an API key of Cloudflare")
	}
	s.publicNames.mutex.Lock()
	defer s.publicNames.mutex.Unlock()
	account := cloudflare.Account{URL: s.publicNames.url, Key: key}
	zones, err := account.Zones(ctx)
	if err != nil {
		return nil, accountError(err)
	}
	if len(zones) == 0 {
		return nil, invalid("the API key reaches no domain. It needs the permissions Zone Read, DNS Edit and Cloudflare Tunnel Edit")
	}
	accountID := zones[0].Account.ID
	for _, zone := range zones {
		if zone.Account.ID != accountID {
			return nil, invalid("the API key reaches domains of several accounts. Create one for a single account")
		}
	}
	authority, err := s.store.Authority(ctx)
	if err != nil {
		return nil, err
	}
	err = s.store.Read(ctx, func(tx *store.Tx) error {
		saved, err := tx.Cloudflare()
		if err == nil && saved.AccountID != accountID {
			return invalid("the cluster uses another Cloudflare account. Run `fk cloudflare disconnect` first")
		}
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	// The name finds the tunnel again after a crash before the next write.
	tunnelID, token, err := account.OpenTunnel(ctx, accountID, "firekeeper-"+authority.ID, "unix:"+model.PublicSocket)
	if err != nil {
		return nil, accountError(err)
	}
	err = s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error {
		if err := tx.SaveCloudflare(store.Cloudflare{
			AccountID: accountID, TunnelID: tunnelID, APIKey: s.secrets.seal(apiKeyName, []byte(key)), TunnelToken: s.secrets.seal(tunnelTokenName, []byte(token)),
		}); err != nil {
			return err
		}
		return tx.AddEvent(store.Event{Kind: "cloudflare.connected", Message: "connected the cluster to a Cloudflare account"})
	})
	if err != nil {
		return nil, err
	}
	status := &pb.Cloudflare{Connected: true, Domains: domainsOf(zones)}
	s.publicNames.status.Store(status)
	s.fleet.allIntentsChanged()
	s.fleet.ring()
	return connect.NewResponse(&pb.CloudflareServiceConnectResponse{Cloudflare: status}), nil
}

func (s cloudflareService) Disconnect(ctx context.Context, _ *connect.Request[pb.CloudflareServiceDisconnectRequest]) (*connect.Response[pb.CloudflareServiceDisconnectResponse], error) {
	err := s.store.Write(ctx, callerOf(ctx).Name, func(tx *store.Tx) error {
		tunnel, err := tx.Cloudflare()
		if errors.Is(err, store.ErrNotFound) || err == nil && tunnel.Leaving {
			return nil
		}
		if err != nil {
			return err
		}
		tunnel.Leaving = true
		if err := tx.SaveCloudflare(tunnel); err != nil {
			return err
		}
		return tx.AddEvent(store.Event{Kind: "cloudflare.leaving", Message: "disconnects the cluster from Cloudflare"})
	})
	if err != nil {
		return nil, err
	}
	s.fleet.allIntentsChanged()
	s.fleet.ring()
	return connect.NewResponse(&pb.CloudflareServiceDisconnectResponse{}), nil
}

// accountError shows a failure of Cloudflare to the user.
func accountError(err error) error {
	if errors.Is(err, cloudflare.ErrKey) {
		return invalid("%v. It needs the permissions Zone Read, DNS Edit and Cloudflare Tunnel Edit", err)
	}
	return connect.NewError(connect.CodeUnavailable, err)
}
