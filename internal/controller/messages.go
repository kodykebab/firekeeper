package controller

import (
	"context"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
)

const (
	// messagePasses is how often the controller looks for problems during the message delay.
	messagePasses = 8
	// deliveriesPerPass keeps a slow channel from holding the others for long.
	deliveriesPerPass = 10
)

func (c Configuration) messageDelay() time.Duration {
	if c.MessageDelay == 0 {
		return defaultMessageDelay
	}
	return c.MessageDelay
}

// sendMessages looks for problems and sends the messages that wait.
func (c *Controller) sendMessages(ctx context.Context) {
	startedAt := time.Now()
	retryAt := map[string]time.Time{}
	pass := time.NewTicker(c.configuration.messageDelay() / messagePasses)
	defer pass.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-pass.C:
			if err := c.updateProblems(ctx, startedAt, now); err != nil && ctx.Err() == nil {
				c.log.Error("cannot update the known problems", "error", err)
			}
			if err := c.deliver(ctx, retryAt); err != nil && ctx.Err() == nil {
				c.log.Error("cannot deliver the messages", "error", err)
			}
		}
	}
}

// deliver keeps the order in each channel. A message can arrive twice when the controller ends before it saves the delivery.
func (c *Controller) deliver(ctx context.Context, retryAt map[string]time.Time) error {
	var channels []store.Channel
	var waiting []store.WaitingMessage
	err := c.store.Read(ctx, func(tx *store.Tx) (err error) {
		if channels, err = tx.Channels(); err != nil {
			return err
		}
		waiting, err = tx.WaitingMessages()
		return err
	})
	if err != nil {
		return err
	}
	tried := map[string]int{}
	for _, message := range waiting {
		if tried[message.Channel] == deliveriesPerPass || time.Now().Before(retryAt[message.Channel]) {
			continue
		}
		tried[message.Channel]++
		index := slices.IndexFunc(channels, func(channel store.Channel) bool { return channel.Name == message.Channel })
		problem := ""
		channel, err := c.openChannel(channels[index])
		if err == nil {
			err = channel.Send(ctx, message.Message)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			problem = err.Error()
			retryAt[message.Channel] = time.Now().Add(c.configuration.messageDelay() / 2)
		}
		if err := c.saveDelivery(ctx, message, channels[index].Problem, problem); err != nil {
			return err
		}
		channels[index].Problem = problem
	}
	return nil
}

func (c *Controller) saveDelivery(ctx context.Context, message store.WaitingMessage, before, problem string) error {
	return c.store.Write(ctx, actorController, func(tx *store.Tx) error {
		if err := tx.SaveDelivery(message, problem); err != nil {
			return err
		}
		if problem == "" || before != "" {
			return nil
		}
		return tx.AddEvent(store.Event{Kind: "channel.failed", Severity: store.SeverityError, Message: "a message did not arrive in the channel " + message.Channel + ": " + problem})
	})
}
