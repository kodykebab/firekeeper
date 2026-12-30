package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func doctorCommand() *cobra.Command {
	return &cobra.Command{Use: "doctor", Short: "Check installed services, runtime access and controller connectivity", Args: arguments(0, 0), RunE: func(cmd *cobra.Command, _ []string) error {
		ctx := cmd.Context()
		fmt.Println("CLI", version)
		h, err := localSetup(ctx)
		if err != nil {
			return err
		}
		var c *client
		if h.controller {
			if !installed(controllerConfig) {
				return errors.New("controller not initialized. Run fk setup")
			}
			if !serviceActive(ctx, controllerProgram) {
				return errors.New("controller inactive. Check systemctl status firekeeper-controller")
			}
			c, err = localController()
		} else if !h.agent {
			c, err = newClient()
		}
		if err != nil {
			return err
		}
		if c != nil {
			if err := c.checkController(ctx); err != nil {
				return err
			}
			fmt.Println("Controller connected. This device has access.")
		}
		if h.agent {
			if !installed(agentConfig) {
				return errors.New("agent not configured. Run fk setup")
			}
			fingerprint, err := agentCheck(ctx)
			if err != nil {
				return err
			}
			fmt.Println("Runtime accessible to the agent.")
			if fingerprint == "unenrolled" {
				return errors.New("agent not enrolled. Run fk setup")
			}
			fmt.Println("Agent fingerprint:", fingerprint)
			if !serviceActive(ctx, agentProgram) {
				return errors.New("agent inactive. Check systemctl status firekeeper-agent")
			}
			if c == nil {
				fmt.Println("Agent active. Verify approval and connectivity with fk node list on the controller.")
				return nil
			}
			if err := c.checkNode(ctx, fingerprint); err != nil {
				return err
			}
			fmt.Println("Agent online and ready.")
		}
		return nil
	}}
}

func serviceActive(ctx context.Context, name string) bool {
	return localCommand(ctx, callTimeout, nil, io.Discard, "systemctl", "is-active", "--quiet", name) == nil
}

func agentCheck(ctx context.Context) (string, error) {
	var out strings.Builder
	err := localCommand(ctx, inspectTimeout, os.Stdin, &out, "sudo", "-u", "firekeeper", "/usr/bin/firekeeper-agent", "check")
	return strings.TrimSpace(out.String()), err
}

func (c *client) checkController(ctx context.Context) error {
	_, err := read(ctx, c.identities.WhoAmI, &pb.WhoAmIRequest{})
	return err
}

func (c *client) localNode(ctx context.Context, fingerprint string) (*pb.Node, error) {
	result, err := read(ctx, c.nodes.List, &pb.NodeServiceListRequest{})
	if err != nil {
		return nil, err
	}
	for _, node := range result.GetNodes() {
		if node.GetFingerprint() == fingerprint {
			return node, nil
		}
	}
	return nil, errors.New("the controller does not list the local agent fingerprint. Check the controller and device permissions")
}

func (c *client) checkNode(ctx context.Context, fingerprint string) error {
	node, err := c.localNode(ctx, fingerprint)
	if err != nil {
		return err
	}
	if !node.GetApproved() {
		return fmt.Errorf("%s needs approval. Run fk setup", node.GetName())
	}
	if node.GetConnectivity() != pb.Connectivity_CONNECTIVITY_ONLINE || !node.GetReady() {
		return fmt.Errorf("%s is not ready (%s). Run fk node show %s", node.GetName(), nodeState(node), node.GetName())
	}
	return nil
}
