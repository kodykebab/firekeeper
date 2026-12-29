package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

const tunnelSetup = "On the node with the router, run: sudo firekeeper-agent-setup cloudflare"

func cloudflareCommand() *cobra.Command {
	command := &cobra.Command{Use: "cloudflare", Short: "Give public apps names in your own domain through Cloudflare"}
	command.AddCommand(cloudflareConnectCommand(), cloudflareStatusCommand(), cloudflareDisconnectCommand())
	return command
}

func cloudflareConnectCommand() *cobra.Command {
	return &cobra.Command{
		Use: "connect", Short: "Save an API key and create the tunnel. The key comes from standard input", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			key, err := readSecret(command.Context(), "API key: ")
			if err != nil {
				return err
			}
			response, err := read(command.Context(), c.cloudflare.Connect, &pb.CloudflareServiceConnectRequest{ApiKey: string(key)})
			if err != nil {
				return err
			}
			return show(command, response.GetCloudflare(), func() {
				fmt.Printf("Connected. A route can use names in %s.\n%s\n", strings.Join(response.GetCloudflare().GetDomains(), ", "), tunnelSetup)
			})
		}),
	}
}

func cloudflareStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use: "status", Short: "Show the domains and the public names", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.cloudflare.Get, &pb.CloudflareServiceGetRequest{})
			if err != nil {
				return err
			}
			return show(command, response.GetCloudflare(), func() { showCloudflare(response.GetCloudflare()) })
		}),
	}
}

func showCloudflare(status *pb.Cloudflare) {
	if !status.GetConnected() {
		fmt.Println("The cluster is not connected to Cloudflare. Run: fk cloudflare connect")
		return
	}
	tunnel := "online"
	switch {
	case status.GetLeaving():
		tunnel = "Firekeeper deletes it and its names"
	case !status.GetOnline():
		tunnel = "offline. " + tunnelSetup
	}
	rows := [][]string{{"Domains", strings.Join(status.GetDomains(), ", ")}, {"Tunnel", tunnel}}
	if status.GetProblem() != "" {
		rows = append(rows, []string{"Problem", status.GetProblem()})
	}
	for _, name := range status.GetNames() {
		state := name.GetProblem()
		if state == "" {
			state = "in Cloudflare"
		}
		rows = append(rows, []string{name.GetHost(), state})
	}
	table(rows...)
}

func cloudflareDisconnectCommand() *cobra.Command {
	return &cobra.Command{
		Use: "disconnect", Short: "Delete the tunnel, its names and the API key", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			_, err := read(command.Context(), c.cloudflare.Disconnect, &pb.CloudflareServiceDisconnectRequest{})
			if err == nil {
				fmt.Println("The names stop at once. Firekeeper now deletes them and the tunnel. To see the result, run: fk cloudflare status")
			}
			return err
		}),
	}
}
