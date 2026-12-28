package controller

import (
	"context"
	"encoding/json"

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
	response := &pb.ListChannelsResponse{}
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
			})
		}
		return nil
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
		if err := tx.SaveChannel(name, s.secrets.seal(channelName+name, encoded)); err != nil {
			return nil, err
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
