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
	set.AddCommand(ntfyCommand(), gotifyCommand(), discordCommand(), telegramCommand(), emailCommand(), webhookCommand())
	command.AddCommand(channelListCommand(), set, channelFilterCommand(), channelRemoveCommand())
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
				rows := [][]string{{"CHANNEL", "KIND", "HOST", "FILTER", "LAST MESSAGE", "STATE"}}
				for _, channel := range response.GetChannels() {
					state := mark(good, "ok")
					if channel.GetProblem() != "" {
						state = mark(bad, "FAILED: "+channel.GetProblem())
					}
					rows = append(rows, []string{channel.GetName(), strings.ToLower(word(channel.GetKind(), "CHANNEL_KIND_")), channel.GetHost(), filterText(channel.GetFilter()), localTime(channel.GetSentAt()), state})
				}
				table(rows...)
			})
		}),
	}
}

func filterText(filter *pb.ChannelFilter) string {
	var parts []string
	if filter.GetErrorsOnly() {
		parts = append(parts, "errors only")
	}
	if len(filter.GetCategories()) > 0 {
		parts = append(parts, strings.Join(filter.GetCategories(), ","))
	}
	if len(filter.GetStacks()) > 0 {
		parts = append(parts, "stacks "+strings.Join(filter.GetStacks(), ","))
	}
	if len(parts) == 0 {
		return "all"
	}
	return strings.Join(parts, " / ")
}

func channelFilterFlags(command *cobra.Command, filter *pb.ChannelFilter) {
	flags := command.Flags()
	flags.BoolVar(&filter.ErrorsOnly, "errors-only", false, "omit warnings")
	flags.StringSliceVar(&filter.Categories, "category", nil, "nodes, storage, workloads, deployments, backups, updates or tasks (repeat or separate with commas)")
	flags.StringSliceVar(&filter.Stacks, "stack", nil, "only these stacks (repeat or separate with commas). Include nodes or storage explicitly for cluster alerts")
}

func channelFilterCommand() *cobra.Command {
	filter := &pb.ChannelFilter{}
	var all bool
	command := &cobra.Command{
		Use: "filter NAME", Short: "Replace the filter for new problems without changing the destination",
		Example: "  fk channel filter phone --errors-only --category deployments,backups --stack shop\n  fk channel filter phone --all",
		Args:    arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if !all && !filter.ErrorsOnly && len(filter.Categories)+len(filter.Stacks) == 0 {
				return usageError("choose a filter or use --all to receive everything")
			}
			_, err := change(command.Context(), c, c.channels.FilterChannel, &pb.FilterChannelRequest{Name: given[0], Filter: filter})
			return err
		}),
	}
	channelFilterFlags(command, filter)
	command.Flags().BoolVar(&all, "all", false, "receive every message")
	for _, flag := range []string{"errors-only", "category", "stack"} {
		command.MarkFlagsMutuallyExclusive("all", flag)
	}
	return command
}

func ntfyCommand() *cobra.Command {
	request := &pb.SetChannelRequest{Kind: pb.ChannelKind_CHANNEL_KIND_NTFY}
	command := setChannelCommand(request, &request.Url, "ntfy", "Send to a topic of ntfy", "URL")
	command.Long = "A topic of ntfy.sh works like a password. Use a long random name, such as https://ntfy.sh/fk-8c1fh2m0qz.\n\n" + command.Long
	command.Flags().Var(tokenFile{request}, "token", "file with an access token")
	return command
}

func webhookCommand() *cobra.Command {
	request := &pb.SetChannelRequest{Kind: pb.ChannelKind_CHANNEL_KIND_WEBHOOK}
	command := setChannelCommand(request, &request.Url, "webhook", "Send JSON to a URL", "URL")
	command.Flags().Var(tokenFile{request}, "token", "file with an access token")
	return command
}

func discordCommand() *cobra.Command {
	request := &pb.SetChannelRequest{Kind: pb.ChannelKind_CHANNEL_KIND_DISCORD}
	command := setChannelCommand(request, &request.Url, "discord", "Send to a channel of Discord", "URL of the webhook")
	return command
}

func gotifyCommand() *cobra.Command {
	request := &pb.SetChannelRequest{Kind: pb.ChannelKind_CHANNEL_KIND_GOTIFY}
	command := setChannelCommand(request, &request.Token, "gotify", "Send to an app of Gotify", "token of the app")
	command.Flags().StringVar(&request.Url, "url", "", "URL of the server, such as https://gotify.example.com")
	command.MarkFlagRequired("url")
	return command
}

func telegramCommand() *cobra.Command {
	request := &pb.SetChannelRequest{Kind: pb.ChannelKind_CHANNEL_KIND_TELEGRAM}
	command := setChannelCommand(request, &request.Token, "telegram", "Send to a chat of Telegram", "token of the bot")
	command.Flags().StringVar(&request.Recipient, "chat", "", "ID of the chat, or @NAME of a public channel")
	command.MarkFlagRequired("chat")
	return command
}

func emailCommand() *cobra.Command {
	request := &pb.SetChannelRequest{Kind: pb.ChannelKind_CHANNEL_KIND_EMAIL}
	command := setChannelCommand(request, &request.Token, "email", "Send emails", "password")
	command.Long += " An empty password means no login."
	command.Flags().StringVar(&request.Url, "server", "", "mail server, such as smtps://smtp.example.com")
	command.Flags().StringVar(&request.Sender, "from", "", "address of the sender")
	command.Flags().StringVar(&request.Recipient, "to", "", "address of the recipient")
	command.Flags().StringVar(&request.User, "user", "", "name for the login, if it is not the address of the sender")
	for _, flag := range []string{"server", "from", "to"} {
		command.MarkFlagRequired(flag)
	}
	return command
}

// setChannelCommand reads the secret from standard input. Flags can fill the rest of the request.
func setChannelCommand(request *pb.SetChannelRequest, secret *string, use, summary, name string) *cobra.Command {
	filter := &pb.ChannelFilter{}
	command := &cobra.Command{
		Use: use + " NAME", Short: summary + ". The " + name + " comes from standard input", Args: arguments(1, 1),
		Long: "The " + name + " comes from standard input, because it is a secret. Firekeeper sends a first message at once, and saves the channel only when it arrives.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if filter.ErrorsOnly || len(filter.Categories)+len(filter.Stacks) > 0 {
				channels, err := read(command.Context(), c.channels.ListChannels, &pb.ListChannelsRequest{})
				if err != nil {
					return err
				}
				if !channels.GetSupportsFilters() {
					return usageError("upgrade the controller before filtering channels")
				}
				request.Filter = filter
			}
			content, err := readSecret(command.Context(), "The "+name+": ")
			if err != nil {
				return err
			}
			*secret, request.Name = strings.TrimSpace(string(content)), given[0]
			if _, err := change(command.Context(), c, c.channels.SetChannel, request); err != nil {
				return err
			}
			fmt.Println("The first message arrived. The channel is saved.")
			return nil
		}),
	}
	channelFilterFlags(command, filter)
	return command
}

// tokenFile is a flag that reads the token from a file.
type tokenFile struct{ request *pb.SetChannelRequest }

func (f tokenFile) String() string { return "" }
func (f tokenFile) Type() string   { return "string" }

func (f tokenFile) Set(path string) error {
	token, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	f.request.Token = strings.TrimSpace(string(token))
	return nil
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
