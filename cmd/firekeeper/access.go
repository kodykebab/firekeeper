package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

// maximumForwards limits the open connections of one `fk forward`.
const maximumForwards = 64

// ticket waits longer than other calls, because the controller first wakes a host that sleeps.
func (c *client) ticket(ctx context.Context, request *pb.CreateTicketRequest) (*pb.CreateTicketResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, hostWakeTimeout)
	defer cancel()
	response, err := c.access.CreateTicket(ctx, connect.NewRequest(request))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

// openTunnel gets a ticket and connects through the agent to one port of a workload.
func (c *client) openTunnel(ctx context.Context, workloadID string, port uint16) (net.Conn, error) {
	response, err := c.ticket(ctx, &pb.CreateTicketRequest{WorkloadId: workloadID, Port: uint32(port)})
	if err != nil {
		return nil, err
	}
	ticket := identity.SignedTicket{Content: response.GetTicket(), Signature: response.GetSignature()}
	connection, err := tunnel.Open(ctx, c.key, tunnel.Node{Key: response.GetAgentPublicKey(), Addresses: response.GetAgentAddresses()}, ticket)
	return connection, tunnelError(err)
}

func sshCommand() *cobra.Command {
	return &cobra.Command{
		Use: "ssh STACK/WORKLOAD [-- ARGS]", Short: "Open an SSH session to a workload", Args: arguments(1, math.MaxInt),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			workload, err := c.findOne(command.Context(), given[0])
			if err != nil {
				return err
			}
			if !workload.GetHasSsh() {
				return usageError("%s/%s has no ssh section in its manifest", workload.GetStack(), workload.GetName())
			}
			program, err := exec.LookPath("ssh")
			if err != nil {
				return err
			}
			self, err := os.Executable()
			if err != nil {
				return err
			}
			// ssh replaces this process, so it owns the terminal, the signals and the exit code.
			return syscall.Exec(program, sshArguments(self, workload, given[1:]), os.Environ())
		}),
	}
}

func sshArguments(self string, workload *pb.Workload, extra []string) []string {
	// ssh itself passes ProxyCommand to a shell and expands percent signs in it.
	quoted := "'" + strings.ReplaceAll(strings.ReplaceAll(self, "'", `'\''`), "%", "%%") + "'"
	alias := "firekeeper-" + workload.GetId()
	return append([]string{
		"ssh", "-o", fmt.Sprintf("ProxyCommand=%s tunnel %s %d", quoted, workload.GetId(), workload.GetSshPort()),
		"-o", "HostKeyAlias=" + alias, "-l", workload.GetSshUser(), alias,
	}, extra...)
}

// tunnelCommand connects the standard input and output to a workload. `fk ssh` uses it.
func tunnelCommand() *cobra.Command {
	return &cobra.Command{
		Use: "tunnel WORKLOAD_ID PORT", Hidden: true, Args: arguments(2, 2),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			port, err := parsePort(given[1])
			if err != nil {
				return err
			}
			connection, err := c.openTunnel(command.Context(), given[0], port)
			if err != nil {
				return err
			}
			defer context.AfterFunc(command.Context(), func() { connection.Close() })()
			tunnel.Join(connection, standardStreams{os.Stdin, os.Stdout})
			return nil
		}),
	}
}

type standardStreams struct {
	io.Reader
	output *os.File
}

func (s standardStreams) Write(data []byte) (int, error) { return s.output.Write(data) }

// Close ends the output. The end of the output tells ssh that the connection is over.
func (s standardStreams) Close() error { return s.output.Close() }

func forwardCommand() *cobra.Command {
	return &cobra.Command{
		Use: "forward STACK/WORKLOAD [LOCAL:]PORT", Short: "Connect a local port to a port of a workload", Args: arguments(2, 2),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			localText, portText, found := strings.Cut(given[1], ":")
			if !found {
				portText = localText
			}
			port, err := parsePort(portText)
			if err != nil {
				return err
			}
			local, err := parsePort(localText)
			if err != nil {
				return err
			}
			workload, err := c.findOne(command.Context(), given[0])
			if err != nil {
				return err
			}
			// The first tunnel shows a missing right or a closed port before a program connects.
			first, err := c.openTunnel(command.Context(), workload.GetId(), port)
			if err != nil {
				return err
			}
			first.Close()
			listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(local))))
			if err != nil {
				return err
			}
			fmt.Printf("%s goes to port %d of %s/%s. Press Ctrl-C to stop.\n", listener.Addr(), port, workload.GetStack(), workload.GetName())
			return c.forward(command.Context(), listener, workload.GetId(), port)
		}),
	}
}

// forward gives each local connection its own ticket and tunnel until the context ends.
func (c *client) forward(ctx context.Context, listener net.Listener, workloadID string, port uint16) error {
	defer context.AfterFunc(ctx, func() { listener.Close() })()
	defer listener.Close()
	slots := make(chan struct{}, maximumForwards)
	for {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil
		}
		local, err := listener.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		go func() {
			defer func() { <-slots }()
			defer local.Close()
			connection, err := c.openTunnel(ctx, workloadID, port)
			if err != nil {
				fmt.Fprintln(os.Stderr, "fk:", message(err))
				return
			}
			tunnel.Join(local, connection)
		}()
	}
}

func parsePort(text string) (uint16, error) {
	port, err := strconv.ParseUint(text, 10, 16)
	if err != nil || port == 0 {
		return 0, usageError("%q is not a port from 1 to 65535", text)
	}
	return uint16(port), nil
}
