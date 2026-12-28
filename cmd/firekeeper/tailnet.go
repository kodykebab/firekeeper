package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

const (
	tailnetPoll    = 2 * time.Second
	tailnetTimeout = 15 * time.Minute
)

func tailnetCommand() *cobra.Command {
	command := &cobra.Command{Use: "tailnet", Short: "Open the web UI on any device through your Tailscale network"}
	command.AddCommand(tailnetConnectCommand(), tailnetStatusCommand(), tailnetDisconnectCommand())
	return command
}

func tailnetConnectCommand() *cobra.Command {
	return &cobra.Command{
		Use: "connect", Short: "Connect the controller to your Tailscale network", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.tailnet.Connect, &pb.ConnectRequest{})
			if err != nil {
				return err
			}
			status, err := c.followTailnet(command.Context(), response.GetTailnet())
			if err != nil {
				return err
			}
			return show(command, status, func() {
				fmt.Printf("The web UI is at https://%s\nTo add a phone or another browser, run: fk device invite\n", status.GetHost())
			})
		}),
	}
}

// followTailnet says each step of the user and returns when the web UI is ready.
func (c *client) followTailnet(ctx context.Context, status *pb.Tailnet) (*pb.Tailnet, error) {
	ctx, cancel := context.WithTimeout(ctx, tailnetTimeout)
	defer cancel()
	said := ""
	for {
		text := tailnetText(status)
		if status.GetState() == pb.TailnetState_TAILNET_STATE_ONLINE {
			return status, nil
		}
		if text != said {
			fmt.Fprintln(os.Stderr, text)
			said = text
		}
		select {
		case <-ctx.Done():
			return nil, exitError{exitUnfinished, errors.New("the connection is not ready. Run `fk tailnet connect` again to continue")}
		case <-time.After(tailnetPoll):
		}
		response, err := read(ctx, c.tailnet.Get, &pb.TailnetServiceGetRequest{})
		if err != nil {
			return nil, err
		}
		status = response.GetTailnet()
	}
}

func tailnetText(status *pb.Tailnet) string {
	switch status.GetState() {
	case pb.TailnetState_TAILNET_STATE_OFF:
		return "The controller is not in a Tailscale network. Run: fk tailnet connect"
	case pb.TailnetState_TAILNET_STATE_NEEDS_LOGIN:
		return "Open this link and sign in to Tailscale:\n\n  " + status.GetLoginUrl() + "\n"
	case pb.TailnetState_TAILNET_STATE_NEEDS_APPROVAL:
		return "An admin of your Tailscale network must approve the machine: https://login.tailscale.com/admin/machines"
	case pb.TailnetState_TAILNET_STATE_NEEDS_HTTPS:
		return "Turn on MagicDNS and HTTPS certificates: https://login.tailscale.com/admin/dns"
	case pb.TailnetState_TAILNET_STATE_NEEDS_CERTIFICATE:
		if status.GetProblem() != "" {
			return "The certificate for " + status.GetHost() + " failed. The controller tries again within 15 minutes. " + status.GetProblem()
		}
		return "Waiting for the certificate of " + status.GetHost()
	case pb.TailnetState_TAILNET_STATE_ONLINE:
		return "The web UI is at https://" + status.GetHost()
	}
	return "Connecting to Tailscale"
}

func tailnetStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use: "status", Short: "Show the address of the web UI", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.tailnet.Get, &pb.TailnetServiceGetRequest{})
			if err != nil {
				return err
			}
			return show(command, response.GetTailnet(), func() { fmt.Println(tailnetText(response.GetTailnet())) })
		}),
	}
}

func tailnetDisconnectCommand() *cobra.Command {
	return &cobra.Command{
		Use: "disconnect", Short: "Take the controller out of your Tailscale network", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			_, err := read(command.Context(), c.tailnet.Disconnect, &pb.DisconnectRequest{})
			return err
		}),
	}
}
