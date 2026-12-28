package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

// openShell gets a ticket and starts a command in the container of a workload. No command means a shell.
func (c *client) openShell(ctx context.Context, workloadID string, terminal bool, command []string) (*tunnel.Shell, error) {
	response, err := read(ctx, c.access.CreateTicket, &pb.CreateTicketRequest{WorkloadId: workloadID, Shell: true})
	if err != nil {
		return nil, err
	}
	ticket := identity.SignedTicket{Content: response.GetTicket(), Signature: response.GetSignature()}
	shell, err := tunnel.OpenShell(ctx, c.key, tunnel.Node{Key: response.GetAgentPublicKey(), Addresses: response.GetAgentAddresses()}, ticket, terminal, command)
	return shell, tunnelError(err)
}

func shellAccessCommand() *cobra.Command {
	return &cobra.Command{
		Use: "shell-access [on|off]", Short: "Show or change whether admins can open shells in containers", Args: arguments(0, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if len(given) == 1 {
				if given[0] != "on" && given[0] != "off" {
					return usageError("use on or off")
				}
				if _, err := change(command.Context(), c, c.access.AllowShells, &pb.AllowShellsRequest{Allowed: given[0] == "on"}); err != nil {
					return err
				}
			}
			response, err := read(command.Context(), c.access.GetShellsAllowed, &pb.GetShellsAllowedRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				if response.GetAllowed() {
					fmt.Println("Shells are on. Admins can use `fk shell`.")
				} else {
					fmt.Println("Shells are off.")
				}
			})
		}),
	}
}

func shellCommand() *cobra.Command {
	return &cobra.Command{
		Use: "shell STACK/WORKLOAD [-- COMMAND]", Short: "Open a shell in a container, or run a command in it", Args: arguments(1, math.MaxInt),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			workload, err := c.findOne(command.Context(), given[0])
			if err != nil {
				return err
			}
			input := int(os.Stdin.Fd())
			terminal := term.IsTerminal(input) && term.IsTerminal(int(os.Stdout.Fd()))
			shell, err := c.openShell(command.Context(), workload.GetId(), terminal, given[1:])
			if err != nil {
				return err
			}
			defer shell.Close()
			defer context.AfterFunc(command.Context(), func() { shell.Close() })()
			if terminal {
				// Every key goes to the container, also Ctrl-C.
				before, err := term.MakeRaw(input)
				if err != nil {
					return err
				}
				defer term.Restore(input, before)
				go followSize(command.Context(), shell)
			}
			go func() {
				if _, err := io.Copy(shell, os.Stdin); err == nil {
					shell.CloseInput()
				}
			}()
			exitCode, err := shell.Output(os.Stdout, os.Stderr)
			if command.Context().Err() != nil {
				return exitError{code: 130} // what a shell reports after Ctrl-C
			}
			if err != nil {
				return exitError{exitUnknown, err}
			}
			if exitCode != 0 {
				return exitError{code: exitCode}
			}
			return nil
		}),
	}
}

// followSize sends the size of this terminal now and after each change.
func followSize(ctx context.Context, shell *tunnel.Shell) {
	changed := make(chan os.Signal, 1)
	signal.Notify(changed, syscall.SIGWINCH)
	defer signal.Stop(changed)
	for {
		if columns, rows, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
			shell.Resize(runtime.TerminalSize{Rows: uint16(rows), Columns: uint16(columns)})
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// tunnelError gives an error of a node its exit code.
func tunnelError(err error) error {
	switch {
	case errors.Is(err, tunnel.ErrRefused):
		return exitError{exitNotAllowed, err}
	case err != nil:
		return exitError{exitUnknown, err}
	}
	return nil
}
