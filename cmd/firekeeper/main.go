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
			fmt.Fprintln(os.Stderr, "fk:", message(err))
		}
		os.Exit(exitCode(err))
	}
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use: "fk", Short: "Run containers and VMs on your own machines", SilenceUsage: true, SilenceErrors: true,
		CompletionOptions: cobra.CompletionOptions{HiddenDefaultCmd: true},
	}
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return exitError{exitUsage, err} })
	root.PersistentFlags().Bool("json", false, "print JSON")
	root.AddCommand(
		initCommand(), statusCommand(), diffCommand(), applyCommand(), exportCommand(), removeCommand(),
		listCommand(), showCommand(), startCommand(), stopCommand(), restartCommand(), runCommand(), keepAwakeCommand(), retryCommand(), resolveCommand(),
		eventsCommand(), jobCommand(), nodeCommand(), controllerCommand(), uiCommand(), upgradeCommand(), tailnetCommand(), cloudflareCommand(), gitHubCommand(), previewsCommand(), deviceCommand(), grantCommand(), revokeGrantCommand(), secretCommand(), volumeCommand(), backupCommand(), channelCommand(), logsCommand(),
		deployCommand(), rollbackCommand(), deploysCommand(), envCommand(), databaseCommand(),
		sshCommand(), shellCommand(), shellAccessCommand(), forwardCommand(), tunnelCommand(),
		appCommand(), moveCommand(), discoverCommand(), adoptCommand(), convertCommand(), importCommand(), observeCommand(), unobserveCommand(), topCommand(), idleCommand(), insightsCommand(), prometheusCommand(),
		&cobra.Command{Use: "version", Short: "Print the version", Args: arguments(0, 0), Run: func(*cobra.Command, []string) { fmt.Println(version) }},
	)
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
