package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	// hostWakeTimeout is longer than the controller tries to wake a host.
	hostWakeTimeout = 2 * time.Minute
	wakeTestTimeout = 4 * time.Minute
)

func nodeSleepCommand() *cobra.Command {
	var ignored []string
	command := &cobra.Command{
		Use: "sleep-after NODE TIME|off", Short: "Let the host of a node sleep when nothing needs it", Args: arguments(2, 2),
		Example: "  fk node sleep-after attic 30m --ignore pihole\n  fk node sleep-after attic off",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			request := &pb.SetHostSleepRequest{Id: given[0], Ignored: ignored}
			if given[1] != "off" {
				after, err := time.ParseDuration(given[1])
				if err != nil || after <= 0 {
					return usageError("%q is not a time such as 30m or 2h, and not off", given[1])
				}
				request.After = durationpb.New(after)
			}
			if _, err := change(command.Context(), c, c.nodes.SetHostSleep, request); err != nil {
				return err
			}
			if request.After == nil {
				fmt.Println("The host never sleeps.")
			} else {
				fmt.Printf("The host sleeps when nothing needs it for %s. `fk node show %s` says what keeps it awake.\n", given[1], given[0])
			}
			return nil
		}),
	}
	command.Flags().StringSliceVar(&ignored, "ignore", nil, "container or VM that Firekeeper does not manage, and that may run while the host goes to sleep")
	return command
}

func nodeTestWakeCommand() *cobra.Command {
	var yes bool
	command := &cobra.Command{
		Use: "test-wake NODE", Short: "Suspend a host once and check that it wakes", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			fmt.Printf("The host of %s sleeps for about half a minute, and everything on it stops for that time.\nIf the test fails, the clock of the host wakes it after 3 minutes. If that fails too, somebody must switch it on.\n", given[0])
			if err := confirm(command.Context(), "Test it now?", yes); err != nil {
				return err
			}
			if _, err := change(command.Context(), c, c.nodes.TestWake, &pb.TestWakeRequest{Id: given[0]}); err != nil {
				return err
			}
			var node *pb.Node
			err := working(command.Context(), "Testing the sleep of "+given[0], func(ctx context.Context, _ io.Writer) (err error) {
				node, err = c.awaitNode(ctx, given[0], wakeTestTimeout, func(node *pb.Node) bool { return !node.GetSleep().GetTest().GetRunning() })
				return err
			})
			if err != nil {
				return err
			}
			if problem := node.GetSleep().GetTest().GetProblem(); problem != "" {
				return exitError{exitUnfinished, errors.New("the test failed: " + problem)}
			}
			fmt.Println(wakeTestText(node.GetSleep().GetTest()))
			return nil
		}),
	}
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	return command
}

func nodeWakeCommand() *cobra.Command {
	return &cobra.Command{
		Use: "wake NODE", Short: "Wake the host of a node over the network", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if _, err := c.wakeHost(command.Context(), given[0]); err != nil {
				return err
			}
			fmt.Println("The host is awake.")
			return nil
		}),
	}
}

// wakeHost wakes the host of a node and waits for its agent.
func (c *client) wakeHost(ctx context.Context, name string) (node *pb.Node, err error) {
	if _, err := change(ctx, c, c.nodes.WakeHost, &pb.WakeHostRequest{Id: name}); err != nil {
		return nil, err
	}
	err = working(ctx, "Waking "+name, func(ctx context.Context, _ io.Writer) (err error) {
		node, err = c.awaitNode(ctx, name, hostWakeTimeout, func(node *pb.Node) bool { return node.GetConnectivity() == pb.Connectivity_CONNECTIVITY_ONLINE })
		return err
	})
	return node, err
}

func (c *client) awaitNode(ctx context.Context, name string, timeout time.Duration, done func(*pb.Node) bool) (*pb.Node, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		response, err := read(ctx, c.nodes.Get, &pb.NodeServiceGetRequest{Id: name})
		if err == nil && done(response.GetNode()) {
			return response.GetNode(), nil
		}
		if err != nil && ctx.Err() == nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, exitError{exitUnfinished, fmt.Errorf("the node %s did not come back within %s", name, timeout)}
		case <-time.After(time.Second):
		}
	}
}

func wakeTestText(test *pb.WakeTest) string {
	switch {
	case test.GetRunning():
		return "runs now"
	case test.GetAt() == nil:
		return "never"
	case test.GetProblem() != "":
		return "failed at " + localTime(test.GetAt()) + ": " + test.GetProblem()
	}
	return fmt.Sprintf("passed at %s, awake after %s", localTime(test.GetAt()), test.GetTook().AsDuration().Round(100*time.Millisecond))
}

func hostSleepText(sleep *pb.HostSleep) string {
	if sleep.GetAfter() == nil {
		return "never"
	}
	text := "after " + model.Duration(sleep.GetAfter().AsDuration()).String()
	if len(sleep.GetIgnored()) > 0 {
		text += ", also while these run: " + strings.Join(sleep.GetIgnored(), ", ")
	}
	return text
}
