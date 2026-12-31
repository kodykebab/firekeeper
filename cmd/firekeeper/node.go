package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

func nodeCommand() *cobra.Command {
	command := &cobra.Command{Use: "node", Short: "Manage nodes"}
	command.AddCommand(nodeDrainCommand(), nodeMaintenanceCommand(), nodeResumeCommand(), nodeLabelCommand(), nodeInviteCommand(), nodeListCommand(), nodeShowCommand(), nodeApproveCommand(), nodeRemoveCommand(), nodeRecoverCommand(),
		nodeHoldCommand("hold", "Stop all changes on a node. The agent only observes", true),
		nodeHoldCommand("unhold", "End the maintenance hold", false),
		nodeBuildLimitsCommand(), nodeSleepCommand(), nodeTestWakeCommand(), nodeWakeCommand(),
	)
	return command
}

func nodeState(node *pb.Node) string {
	if !node.GetApproved() {
		return "waits for approval"
	}
	if node.GetRefusedMachine() != "" && node.GetConnectivity() != pb.Connectivity_CONNECTIVITY_ONLINE {
		return "refused on another Tailscale machine"
	}
	text := word(node.GetConnectivity(), "CONNECTIVITY_")
	if at := node.GetAnnouncedSleepAt(); at != nil {
		text += " since " + localTime(at)
	}
	return text
}

func printNodes(nodes []*pb.Node) { table(nodeRows(nodes)...) }

func nodeRows(nodes []*pb.Node) [][]string {
	rows := [][]string{{"NODE", "STATE", "HEARD", "NOT READY", "SYSTEM", "FINGERPRINT"}}
	for _, node := range nodes {
		rows = append(rows, []string{
			node.GetName(), markNode(node), age(node.GetLastHeartbeatAge()), strings.Join(node.GetReasons(), ", "),
			node.GetOperatingSystem(), node.GetFingerprint(),
		})
	}
	return rows
}

func nodeInviteCommand() *cobra.Command {
	var trusted bool
	command := &cobra.Command{
		Use: "invite [NAME]", Short: "Create a token for a new node", Args: arguments(0, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			request := &pb.NodeServiceInviteRequest{WithoutApproval: trusted}
			if len(given) > 0 {
				request.Name = given[0]
			}
			response, err := change(command.Context(), c, c.nodes.Invite, request)
			if err != nil {
				return err
			}
			return show(command, response, func() {
				fmt.Printf("Run this on the new node before %s:\n\n  sudo -u firekeeper firekeeper-agent enroll %s\n", localTime(response.GetExpiresAt()), response.GetToken())
			})
		}),
	}
	command.Flags().BoolVar(&trusted, "without-approval", false, "let the node connect without a check of its fingerprint")
	return command
}

func nodeListCommand() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List nodes", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.nodes.List, &pb.NodeServiceListRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() { printNodes(response.GetNodes()) })
		}),
	}
}

func nodeShowCommand() *cobra.Command {
	return &cobra.Command{
		Use: "show NODE", Short: "Show one node", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			response, err := read(command.Context(), c.nodes.Get, &pb.NodeServiceGetRequest{Id: given[0]})
			if err != nil {
				return err
			}
			node := response.GetNode()
			return show(command, response, func() {
				facts(nodeFacts(node)...)
				if obstacles := node.GetSleep().GetObstacles(); len(obstacles) > 0 {
					fmt.Printf("\nThe host stays awake because:\n  %s\n", strings.Join(obstacles, "\n  "))
				}
				if machine := node.GetRefusedMachine(); machine != "" {
					fmt.Printf("\nSomebody used the key of this node on the Tailscale machine %s. If you moved the node, run:\n  fk node approve %s %s\n", machine, node.GetName(), node.GetFingerprint())
				}
			})
		}),
	}
}

func nodeFacts(node *pb.Node) [][]string {
	return [][]string{
		{"Node", node.GetName()}, {"ID", node.GetId()}, {"State", markNode(node)},
		{"Heard", age(node.GetLastHeartbeatAge())}, {"Not ready", strings.Join(node.GetReasons(), ", ")},
		{"System", node.GetOperatingSystem()}, {"Memory", fmt.Sprintf("%d MiB", node.GetMemoryBytes()>>20)},
		{"Addresses", strings.Join(node.GetAddresses(), ", ")}, {"Agent", node.GetAgentVersion()},
		{"Fingerprint", node.GetFingerprint()}, {"Snapshot", localTime(node.GetSnapshotAt())},
		{"Builds", buildLimitsText(node)}, {"Sleep", hostSleepText(node.GetSleep())},
		{"Wake test", wakeTestText(node.GetSleep().GetTest())},
	}
}

func buildLimitsText(node *pb.Node) string {
	limits := node.GetBuildLimits()
	text := fmt.Sprintf("at most %s and %d MiB", model.Duration(limits.GetTime().AsDuration()), limits.GetMemoryBytes()>>20)
	if proto.Equal(limits, node.GetDefaultBuildLimits()) {
		text += " (default)"
	}
	return text
}

func nodeBuildLimitsCommand() *cobra.Command {
	var limit, memory string
	command := &cobra.Command{
		Use: "build-limits NODE", Short: "Change the time and the memory of the builds on a node",
		Example: "  fk node build-limits homelab --time 1h --memory 4Gi\n  fk node build-limits homelab --time default", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			request := &pb.SetBuildLimitsRequest{Id: given[0]}
			switch limit {
			case "":
			case "default":
				request.Time = &durationpb.Duration{}
			default:
				parsed, err := time.ParseDuration(limit)
				if err != nil || parsed <= 0 {
					return usageError("%q is not a time such as 45m or 2h", limit)
				}
				request.Time = durationpb.New(parsed)
			}
			switch memory {
			case "":
			case "default":
				request.MemoryBytes = new(int64)
			default:
				parsed, err := manifest.ParseSize(memory)
				if err != nil {
					return exitError{exitUsage, err}
				}
				request.MemoryBytes = &parsed
			}
			if request.Time == nil && request.MemoryBytes == nil {
				return usageError("use --time, --memory or both. `fk node show %s` shows the limits", given[0])
			}
			if _, err := change(command.Context(), c, c.nodes.SetBuildLimits, request); err != nil {
				return err
			}
			fmt.Println("The next builds use these limits.")
			return nil
		}),
	}
	command.Flags().StringVar(&limit, "time", "", "longest build, such as 1h, or default")
	command.Flags().StringVar(&memory, "memory", "", "memory of a build, such as 4Gi, or default")
	return command
}

func nodeApproveCommand() *cobra.Command {
	return &cobra.Command{
		Use: "approve NODE FINGERPRINT", Short: "Let a node connect after you compared its fingerprint", Args: arguments(2, 2),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			_, err := change(command.Context(), c, c.nodes.Approve, &pb.NodeServiceApproveRequest{Id: given[0], Fingerprint: given[1]})
			if err == nil {
				fmt.Println("The node may connect.")
			}
			return err
		}),
	}
}

func nodeRemoveCommand() *cobra.Command {
	var lost, yes bool
	command := &cobra.Command{
		Use: "remove NODE", Short: "Forget a node that has no stack, or a lost node with its stacks", Args: arguments(1, 1),
		Long: "Forget a node that has no stack.\n\n" +
			"With --lost, Firekeeper also forgets the stacks of the node. Use it when the host is gone for good. Their backups stay, so the stacks can start on another node.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			request := &pb.NodeServiceRemoveRequest{Id: given[0]}
			if lost {
				names, err := c.stacksOf(command.Context(), given[0])
				if err != nil {
					return err
				}
				request.Stacks = int32(len(names))
				fmt.Printf("Firekeeper forgets %s and its stacks: %s\nIf the host starts again, it still runs them, and Firekeeper cannot stop them. Two copies of an app have different data.\n",
					given[0], orDash(strings.Join(names, ", ")))
				if err := confirm(command.Context(), "Is the host lost?", yes); err != nil {
					return err
				}
			}
			_, err := change(command.Context(), c, c.nodes.Remove, request)
			if err == nil {
				fmt.Println("The node is removed.")
			}
			return err
		}),
	}
	command.Flags().BoolVar(&lost, "lost", false, "the host is gone, so forget its stacks too")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	return command
}

func (c *client) stacksOf(ctx context.Context, node string) ([]string, error) {
	response, err := read(ctx, c.stacks.List, &pb.StackServiceListRequest{})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, stack := range response.GetStacks() {
		if stack.GetNode() == node {
			names = append(names, stack.GetName())
		}
	}
	return names, nil
}

func nodeHoldCommand(use, summary string, hold bool) *cobra.Command {
	return &cobra.Command{
		Use: use + " NODE", Short: summary, Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			_, err := change(command.Context(), c, c.nodes.SetHold, &pb.SetHoldRequest{Id: given[0], Hold: hold})
			return err
		}),
	}
}
