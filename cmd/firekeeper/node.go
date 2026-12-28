package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func nodeCommand() *cobra.Command {
	command := &cobra.Command{Use: "node", Short: "Manage nodes"}
	command.AddCommand(nodeInviteCommand(), nodeListCommand(), nodeShowCommand(), nodeApproveCommand(), nodeRemoveCommand(), nodeRecoverCommand(),
		nodeHoldCommand("hold", "Stop all changes on a node. The agent only observes", true),
		nodeHoldCommand("unhold", "End the maintenance hold", false),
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
		text += ", announced sleep at " + localTime(at)
	}
	return text
}

func printNodes(nodes []*pb.Node) {
	rows := [][]string{{"NODE", "STATE", "HEARD", "NOT READY", "SYSTEM", "FINGERPRINT"}}
	for _, node := range nodes {
		rows = append(rows, []string{
			node.GetName(), nodeState(node), age(node.GetLastHeartbeatAge()), strings.Join(node.GetReasons(), ", "),
			node.GetOperatingSystem(), node.GetFingerprint(),
		})
	}
	table(rows...)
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
				table(
					[]string{"Node", node.GetName()}, []string{"ID", node.GetId()}, []string{"State", nodeState(node)},
					[]string{"Heard", age(node.GetLastHeartbeatAge())}, []string{"Not ready", strings.Join(node.GetReasons(), ", ")},
					[]string{"System", node.GetOperatingSystem()}, []string{"Memory", fmt.Sprintf("%d MiB", node.GetMemoryBytes()>>20)},
					[]string{"Addresses", strings.Join(node.GetAddresses(), ", ")}, []string{"Agent", node.GetAgentVersion()},
					[]string{"Fingerprint", node.GetFingerprint()}, []string{"Snapshot", localTime(node.GetSnapshotAt())},
				)
				if machine := node.GetRefusedMachine(); machine != "" {
					fmt.Printf("\nSomebody used the key of this node on the Tailscale machine %s. If you moved the node, run:\n  fk node approve %s %s\n", machine, node.GetName(), node.GetFingerprint())
				}
			})
		}),
	}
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
	return &cobra.Command{
		Use: "remove NODE", Short: "Forget a node that has no stack", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			_, err := change(command.Context(), c, c.nodes.Remove, &pb.NodeServiceRemoveRequest{Id: given[0]})
			if err == nil {
				fmt.Println("The node is removed.")
			}
			return err
		}),
	}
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
