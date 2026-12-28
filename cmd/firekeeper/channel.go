package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func channelCommand() *cobra.Command {
	command := &cobra.Command{Use: "channel", Short: "Manage where messages about failures go"}
	set := &cobra.Command{Use: "set", Short: "Add a channel or replace it"}
	set.AddCommand(
		setChannelCommand("ntfy", "Send to a topic of ntfy", "A topic of ntfy.sh works like a password. Use a long random name, such as https://ntfy.sh/fk-8c1fh2m0qz.", pb.ChannelKind_CHANNEL_KIND_NTFY),
		setChannelCommand("webhook", "Send JSON to a URL", "The service gets a POST request with JSON.", pb.ChannelKind_CHANNEL_KIND_WEBHOOK),
	)
	command.AddCommand(channelListCommand(), set, channelRemoveCommand())
	return command
}

func channelListCommand() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List the channels", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.channels.ListChannels, &pb.ListChannelsRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				rows := [][]string{{"CHANNEL", "KIND", "HOST", "LAST MESSAGE", "STATE"}}
				for _, channel := range response.GetChannels() {
					state := "ok"
					if channel.GetProblem() != "" {
						state = "FAILED: " + channel.GetProblem()
					}
					rows = append(rows, []string{channel.GetName(), strings.ToLower(word(channel.GetKind(), "CHANNEL_KIND_")), channel.GetHost(), localTime(channel.GetSentAt()), state})
				}
				table(rows...)
			})
		}),
	}
}

func setChannelCommand(use, summary, long string, kind pb.ChannelKind) *cobra.Command {
	var tokenPath string
	command := &cobra.Command{
		Use: use + " NAME", Short: summary + ". The URL comes from standard input", Args: arguments(1, 1),
		Long: long + "\n\nThe URL comes from standard input, because it is often a secret. Firekeeper sends a first message at once, and saves the channel only when it arrives.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			url, err := readSecret("URL: ")
			if err != nil {
				return err
			}
			request := &pb.SetChannelRequest{Name: given[0], Kind: kind, Url: strings.TrimSpace(string(url))}
			if tokenPath != "" {
				token, err := os.ReadFile(tokenPath)
				if err != nil {
					return exitError{exitUsage, err}
				}
				request.Token = strings.TrimSpace(string(token))
			}
			if _, err := change(command.Context(), c, c.channels.SetChannel, request); err != nil {
				return err
			}
			fmt.Println("The first message arrived. The channel is saved.")
			return nil
		}),
	}
	command.Flags().StringVar(&tokenPath, "token", "", "file with an access token")
	return command
}

func channelRemoveCommand() *cobra.Command {
	return &cobra.Command{
		Use: "rm NAME", Short: "Send no more messages to a channel", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			_, err := change(command.Context(), c, c.channels.RemoveChannel, &pb.RemoveChannelRequest{Name: given[0]})
			return err
		}),
	}
}
