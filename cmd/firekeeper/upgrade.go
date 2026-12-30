package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/snapshot"
)

const (
	upgradePoll = time.Second
	// settleTimeout is how long a host may need until its new version works.
	settleTimeout = 3 * time.Minute

	agentProgram      = "firekeeper-agent"
	controllerProgram = "firekeeper-controller"
)

type upgradeOptions struct {
	packages   string
	ssh        map[string]string
	controller string
	yes        bool
}

func upgradeCommand() *cobra.Command {
	var options upgradeOptions
	command := &cobra.Command{
		Use: "upgrade", Short: "Bring the controller and the agents to the version of this fk, over your SSH access", Args: arguments(0, 0),
		Long: "Bring the controller and the agents to the version of this fk, over your SSH access.\n\n" +
			"fk downloads the packages of this version and checks their signature. With --packages, it takes them from a directory and checks no signature.",
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			directory, err := os.MkdirTemp("", "firekeeper-packages-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(directory)
			return (&upgrade{client: c, upgradeOptions: options, downloads: directory}).run(command.Context())
		}),
	}
	command.Flags().StringVar(&options.packages, "packages", "", "directory with the packages of this version (default: download them)")
	command.Flags().StringToStringVar(&options.ssh, "ssh", nil, "SSH destination of a node, as NODE=DESTINATION (default: the name of the node)")
	command.Flags().StringVar(&options.controller, "controller-ssh", "", "SSH destination of the controller (default: the node with its address, or the address)")
	command.Flags().BoolVarP(&options.yes, "yes", "y", false, "do not ask")
	return command
}

// upgrade replaces the programs of a cluster, one host after the other.
type upgrade struct {
	*client
	upgradeOptions
	nodes []*pb.Node
	// before holds the workloads at the start. They must work after each step.
	before []*pb.Workload
	steps  []upgradeStep
	// release is nil until the first download into the directory downloads.
	release   *release
	downloads string
	// skipped names the nodes that are off.
	skipped []string
}

// upgradeStep replaces one program on one host. The node is empty for the controller.
type upgradeStep struct {
	node, from string
	host       host
	kind       string
	files      []string
}

func (s upgradeStep) name() string { return cmp.Or(s.node, "controller") }

func (u *upgrade) run(ctx context.Context) error {
	if err := u.plan(ctx); err != nil {
		return err
	}
	if len(u.steps) == 0 {
		fmt.Printf("Every host that answers has version %s.\n", version)
		return u.remaining()
	}
	rows := [][]string{{"STEP", "FROM", "TO", "THROUGH"}}
	for _, step := range u.steps {
		rows = append(rows, []string{step.name(), cmp.Or(step.from, "-"), version, step.host.String()})
	}
	table(rows...)
	if err := confirm(ctx, "Upgrade these hosts in this order?", u.yes); err != nil {
		return err
	}
	for _, step := range u.steps {
		if err := u.perform(ctx, step); err != nil {
			return exitError{exitUnfinished, fmt.Errorf("%s: %w\nThe upgrade stopped here. Fix the cause, then run the same command again", step.name(), err)}
		}
	}
	return u.remaining()
}

func (u *upgrade) remaining() error {
	if len(u.skipped) == 0 {
		return nil
	}
	return exitError{exitUnfinished, fmt.Errorf("these nodes are off and keep their version: %s. Run the same command again when they are on", strings.Join(u.skipped, ", "))}
}

func (u *upgrade) perform(ctx context.Context, step upgradeStep) error {
	if step.node == "" {
		if err := u.keepSnapshot(ctx); err != nil {
			return err
		}
	}
	fmt.Printf("%s: installing %s\n", step.name(), version)
	if err := step.host.install(ctx, step.kind, step.files); err != nil {
		return err
	}
	if err := working(ctx, step.name()+": waiting for version "+version, func(ctx context.Context, _ io.Writer) error {
		return u.waitUntil(ctx, func() error { return u.check(ctx, step) })
	}); err != nil {
		return err
	}
	fmt.Printf("%s: works with version %s\n", step.name(), version)
	return nil
}

// keepSnapshot saves the controller as it is now on this computer, and waits until a node has the same snapshot.
func (u *upgrade) keepSnapshot(ctx context.Context) error {
	taken, err := u.saveSnapshot(ctx)
	if err != nil {
		return fmt.Errorf("cannot save a snapshot: %w", err)
	}
	return working(ctx, "controller: waiting until a node has the snapshot", func(ctx context.Context, output io.Writer) error {
		return u.waitUntil(ctx, func() error { return u.copied(ctx, taken, output) })
	})
}

// copied returns nil when a node has the snapshot of that time.
func (u *upgrade) copied(ctx context.Context, taken time.Time, output io.Writer) error {
	response, err := read(ctx, u.client.nodes.List, &pb.NodeServiceListRequest{})
	if err != nil {
		return err
	}
	for _, node := range response.GetNodes() {
		if at := node.GetSnapshotAt(); at != nil && !at.AsTime().Before(taken) {
			fmt.Fprintf(output, "controller: %s has the snapshot too\n", node.GetName())
			return nil
		}
	}
	return errors.New("no node has the new snapshot of the controller")
}

func (u *upgrade) saveSnapshot(ctx context.Context) (at time.Time, err error) {
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	stream, err := u.client.nodes.TakeSnapshot(ctx, connect.NewRequest(&pb.TakeSnapshotRequest{}))
	if err != nil {
		return at, err
	}
	defer stream.Close()
	var content bytes.Buffer
	for stream.Receive() {
		if first := stream.Msg().GetAt(); first != nil {
			at = first.AsTime()
		}
		content.Write(stream.Msg().GetData())
	}
	if err := stream.Err(); err != nil {
		return at, err
	}
	snapshots := snapshot.Directory{Path: filepath.Join(u.home, "snapshots"), Keep: 5}
	if err := snapshots.Save(at, &content); err != nil {
		return at, err
	}
	file, err := snapshots.Open(at)
	if err != nil {
		return at, err
	}
	fmt.Printf("controller: the encrypted snapshot for the way back is %s\n", file.Name())
	return at, file.Close()
}

// check returns what does not work yet after a step.
func (u *upgrade) check(ctx context.Context, step upgradeStep) error {
	me, err := read(ctx, u.identities.WhoAmI, &pb.WhoAmIRequest{})
	if err != nil {
		return err
	}
	if step.node == "" && me.GetControllerVersion() != version {
		return fmt.Errorf("the controller still has version %s", me.GetControllerVersion())
	}
	nodes, err := read(ctx, u.client.nodes.List, &pb.NodeServiceListRequest{})
	if err != nil {
		return err
	}
	workloads, err := read(ctx, u.workloads.List, &pb.WorkloadServiceListRequest{})
	if err != nil {
		return err
	}
	return u.compare(step.node, nodes.GetNodes(), workloads.GetWorkloads())
}

// compare looks at one node after its upgrade, or at all of them after the upgrade of the controller.
func (u *upgrade) compare(changed string, nodes []*pb.Node, workloads []*pb.Workload) error {
	wasOnline := map[string]bool{}
	for _, node := range u.nodes {
		wasOnline[node.GetName()] = node.GetConnectivity() == pb.Connectivity_CONNECTIVITY_ONLINE
	}
	for _, node := range nodes {
		switch name := node.GetName(); {
		case name == changed && node.GetAgentVersion() != version:
			return fmt.Errorf("the agent did not connect with version %s. Its log: sudo journalctl -u firekeeper-agent", version)
		case (name == changed || changed == "" && wasOnline[name]) && node.GetConnectivity() != pb.Connectivity_CONNECTIVITY_ONLINE:
			return fmt.Errorf("%s is not online. The log of its agent: sudo journalctl -u firekeeper-agent", name)
		}
	}
	for _, old := range u.before {
		if changed != "" && old.GetNode() != changed {
			continue
		}
		for _, workload := range workloads {
			// Somebody changed a workload with another generation in the meantime.
			if workload.GetId() == old.GetId() && workload.GetGeneration() == old.GetGeneration() && !works(workload) {
				return fmt.Errorf("%s/%s worked before and is now %s. %s", workload.GetStack(), workload.GetName(), state(workload), reason(workload))
			}
		}
	}
	return nil
}

func (u *upgrade) waitUntil(ctx context.Context, check func() error) error {
	deadline := time.Now().Add(settleTimeout)
	for {
		err := check()
		if err == nil || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(upgradePoll):
		}
	}
}

func works(workload *pb.Workload) bool {
	switch workload.GetSummary() {
	case pb.Summary_SUMMARY_RUNNING, pb.Summary_SUMMARY_ASLEEP, pb.Summary_SUMMARY_READY, pb.Summary_SUMMARY_FAILED:
		return workload.GetFresh()
	}
	return false
}
