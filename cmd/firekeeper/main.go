// The CLI `fk` changes and shows the state of a Firekeeper cluster.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
)

// version is set at build time.
var version = "development"

// Exit codes. Scripts depend on them.
const (
	exitUsage      = 2
	exitNotAllowed = 3
	exitUnknown    = 4
	exitUnfinished = 5
	// exitInterrupted is what a shell reports after Ctrl-C.
	exitInterrupted = 130
)

// exitError carries the exit code of a failure that no API error describes. Without an error, a command in a container
// ended with this code and said why itself.
type exitError struct {
	code int
	error
}

func usageError(format string, values ...any) error {
	return exitError{exitUsage, fmt.Errorf(format, values...)}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newRoot().ExecuteContext(ctx); err != nil {
		if exit, ok := errors.AsType[exitError](err); !ok || exit.error != nil {
			name := "fk:"
			if canAsk() {
				name = paint(bad, name)
			}
			fmt.Fprintln(os.Stderr, name, message(err))
		}
		os.Exit(exitCode(err))
	}
}

func newRoot() *cobra.Command {
	cobra.EnableCommandSorting = false // the groups have the order of their use
	root := &cobra.Command{
		Use: "fk", Short: "Run containers and VMs on your own machines", SilenceUsage: true, SilenceErrors: true,
		CompletionOptions: cobra.CompletionOptions{HiddenDefaultCmd: true},
		PersistentPreRun: func(command *cobra.Command, _ []string) {
			if asJSON, _ := command.Flags().GetBool("json"); asJSON {
				isTerminal = false
			}
		},
	}
	root.RunE = func(command *cobra.Command, _ []string) error {
		if !isTerminal || !hasTerminal() {
			return command.Help()
		}
		c, err := newClient()
		if err != nil {
			command.Help()
			return err
		}
		return c.runDashboard(command.Context())
	}
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return exitError{exitUsage, err} })
	root.PersistentFlags().Bool("json", false, "print JSON")
	groups := []struct {
		title    string
		commands []*cobra.Command
	}{
		{"Look:", []*cobra.Command{statusCommand(), listCommand(), showCommand(), logsCommand(), eventsCommand(), jobCommand(), topCommand(), resourcesCommand(), storageCommand(), topologyCommand(), placementCommand(), rebalanceCommand(), insightsCommand(), idleCommand()}},
		{"Run apps:", []*cobra.Command{deployCommand(), deploysCommand(), rollbackCommand(), appCommand(), databaseCommand(), envCommand(), previewsCommand()}},
		{"Change stacks:", []*cobra.Command{applyCommand(), diffCommand(), exportCommand(), removeCommand(), moveCommand()}},
		{"Control workloads:", []*cobra.Command{startCommand(), stopCommand(), restartCommand(), runCommand(), retryCommand(), resolveCommand(), keepAwakeCommand()}},
		{"Reach workloads:", []*cobra.Command{shellCommand(), sshCommand(), forwardCommand(), tunnelCommand()}},
		{"Keep data:", []*cobra.Command{backupCommand(), recoveryCommand(), volumeCommand(), secretCommand()}},
		{"Take over what runs already:", []*cobra.Command{discoverCommand(), adoptCommand(), convertCommand(), importCommand(), observeCommand(), unobserveCommand()}},
		{"Manage the cluster:", []*cobra.Command{
			setupCommand(), doctorCommand(), initCommand(), nodeCommand(), controllerCommand(), upgradeCommand(), uiCommand(), deviceCommand(), grantCommand(), revokeGrantCommand(), shellAccessCommand(),
			channelCommand(), gitHubCommand(), tailnetCommand(), cloudflareCommand(), prometheusCommand(),
		}},
	}
	for _, group := range groups {
		root.AddGroup(&cobra.Group{ID: group.title, Title: group.title})
		for _, command := range group.commands {
			command.GroupID = group.title
			root.AddCommand(command)
		}
	}
	root.AddCommand(&cobra.Command{Use: "version", Short: "Print the version", Args: arguments(0, 0), Run: func(*cobra.Command, []string) { fmt.Println(version) }})
	return root
}

// arguments is cobra.RangeArgs with the exit code for wrong usage.
func arguments(minimum, maximum int) cobra.PositionalArgs {
	return func(command *cobra.Command, given []string) error {
		if err := cobra.RangeArgs(minimum, maximum)(command, given); err != nil {
			return usageError("%w\nUsage: %s", err, command.UseLine())
		}
		return nil
	}
}

func message(err error) string {
	var api *connect.Error
	if errors.As(err, &api) {
		return api.Message()
	}
	return err.Error()
}

func exitCode(err error) int {
	var exit exitError
	if errors.As(err, &exit) {
		return exit.code
	}
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodeNotFound:
		return exitUsage
	case connect.CodePermissionDenied, connect.CodeUnauthenticated, connect.CodeAborted, connect.CodeAlreadyExists,
		connect.CodeFailedPrecondition, connect.CodeResourceExhausted:
		return exitNotAllowed
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
		return exitUnknown
	}
	return 1
}
