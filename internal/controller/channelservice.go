package controller

import (
	"context"
	"encoding/json"
	"slices"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/message"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

// channelName is in front of the name of a channel in the secret box. A user cannot give a secret such a name.
const channelName = "channel/"

type channelService struct{ *Controller }

func (c *Controller) openChannel(saved store.Channel) (channel message.Channel, err error) {
	content, err := c.secrets.open(channelName+saved.Name, saved.Content)
	if err != nil {
		return channel, err
	}
	return channel, json.Unmarshal(content, &channel)
}

func (s channelService) ListChannels(ctx context.Context, _ *connect.Request[pb.ListChannelsRequest]) (*connect.Response[pb.ListChannelsResponse], error) {
	response := &pb.ListChannelsResponse{SupportsFilters: true}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		channels, err := tx.Channels()
		if err != nil {
			return err
		}
		for _, saved := range channels {
			channel, err := s.openChannel(saved)
			if err != nil {
				return err
			}
			response.Channels = append(response.Channels, &pb.Channel{
				Name: saved.Name, Kind: wire.Enum[pb.ChannelKind](pb.ChannelKind_value, "CHANNEL_KIND_", channel.Kind), Host: channel.Host(),
				SentAt: wire.FromTime(saved.SentAt), Problem: saved.Problem,
				Filter: &pb.ChannelFilter{ErrorsOnly: saved.Filter.ErrorsOnly, Categories: saved.Filter.Categories, Stacks: saved.Filter.Stacks},
			})
		}
		return nil
	})
	return connect.NewResponse(response), err
}

func channelFilter(filter *pb.ChannelFilter) (store.ChannelFilter, error) {
	f := store.ChannelFilter{ErrorsOnly: filter.GetErrorsOnly(), Categories: filter.GetCategories(), Stacks: filter.GetStacks()}
	if f.ErrorsOnly && len(f.Categories) > 0 && !slices.ContainsFunc(f.Categories, func(value string) bool { return value != "storage" }) {
		return f, invalid("storage forecasts are warnings. Include warnings or choose another category")
	}
	for _, category := range f.Categories {
		switch category {
		case "nodes", "storage", "workloads", "deployments", "backups", "tasks", "updates":
		default:
			return f, invalid("choose nodes, storage, workloads, deployments, backups, updates or tasks")
		}
	}
	for _, stack := range f.Stacks {
		if !targetName.MatchString(stack) {
			return f, invalid("a stack name has 1 to 32 lowercase letters, digits or hyphens")
		}
	}
	if len(f.Stacks) > 0 && len(f.Categories) > 0 && !slices.ContainsFunc(f.Categories, func(category string) bool { return category != "nodes" && category != "storage" }) {
		return f, invalid("node and storage alerts have no stack")
	}
	return f, nil
}

func (s channelService) FilterChannel(ctx context.Context, request *connect.Request[pb.FilterChannelRequest]) (*connect.Response[pb.FilterChannelResponse], error) {
	name := request.Msg.GetName()
	if request.Msg.GetFilter() == nil {
		return nil, invalid("provide a channel filter")
	}
	filter, err := channelFilter(request.Msg.GetFilter())
	if err != nil {
		return nil, err
	}
	response := &pb.FilterChannelResponse{}
	err = s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		if err := tx.FilterChannel(name, filter); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "channel.filtered", Message: "the message filter changed for " + name})
	})
	return connect.NewResponse(response), err
}

func (s channelService) SetChannel(ctx context.Context, request *connect.Request[pb.SetChannelRequest]) (*connect.Response[pb.SetChannelResponse], error) {
	name, response := request.Msg.GetName(), &pb.SetChannelResponse{}
	if !targetName.MatchString(name) {
		return nil, invalid("the name of a channel has 1 to 32 lowercase letters, digits or hyphens")
	}
	channel := message.Channel{
		Kind: wire.Name[message.Kind](request.Msg.GetKind(), "CHANNEL_KIND_"), URL: request.Msg.GetUrl(), Token: request.Msg.GetToken(),
		Recipient: request.Msg.GetRecipient(), Sender: request.Msg.GetSender(), User: request.Msg.GetUser(),
	}
	if channel.Kind == message.Telegram {
		channel.URL = message.TelegramServer
	}
	if err := channel.Check(); err != nil {
		return nil, invalid("%v", err)
	}
	filter, err := channelFilter(request.Msg.GetFilter())
	if err != nil {
		return nil, err
	}
	first := model.Message{ID: request.Msg.GetChange().GetRequestId(), Title: "Firekeeper", Text: "Firekeeper sends a message here when something fails, and again when it works."}
	if err := channel.Send(ctx, first); err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	encoded, err := json.Marshal(channel)
	if err != nil {
		return nil, err
	}
	content, err := proto.MarshalOptions{Deterministic: true}.Marshal(request.Msg)
	if err != nil {
		return nil, err
	}
	// A plain hash of the request would let a reader of the database check a guess of the token.
	err = s.changeWithContent(ctx, request.Msg, s.secrets.derive("channel", content), response, func(tx *store.Tx) ([]string, error) {
		// A new destination must never inherit queued alerts or their recoveries.
		pending, err := tx.PendingChannel(name)
		if err != nil {
			return nil, err
		}
		if pending != nil {
			old, err := s.openChannel(*pending)
			if err != nil {
				return nil, err
			}
			if !channel.SameDestination(old) {
				return nil, invalid("this channel has pending messages or open problems. Use a new name for another destination")
			}
		}
		if err := tx.SaveChannel(name, s.secrets.seal(channelName+name, encoded)); err != nil {
			return nil, err
		}
		if request.Msg.GetFilter() != nil {
			if err := tx.FilterChannel(name, filter); err != nil {
				return nil, err
			}
		}
		return nil, tx.AddEvent(store.Event{Kind: "channel.set", Message: "messages about failures go to the channel " + name + " at " + channel.Host()})
	})
	return connect.NewResponse(response), err
}

func (s channelService) RemoveChannel(ctx context.Context, request *connect.Request[pb.RemoveChannelRequest]) (*connect.Response[pb.RemoveChannelResponse], error) {
	response := &pb.RemoveChannelResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		if err := tx.RemoveChannel(request.Msg.GetName()); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "channel.removed", Severity: store.SeverityWarning, Message: "the channel " + request.Msg.GetName() + " gets no more messages"})
	})
	return connect.NewResponse(response), err
}
