package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	wakeInterval = 5 * time.Second
	// suspendTimeout is longer than the one of the agent, so its reason arrives.
	suspendTimeout = 35 * time.Second
)

// WakeHost starts to wake a host. The node becomes ONLINE, or UNREACHABLE when it fails.
func (s nodeService) WakeHost(ctx context.Context, request *connect.Request[pb.WakeHostRequest]) (*connect.Response[pb.WakeHostResponse], error) {
	response := &pb.WakeHostResponse{}
	var node store.Node
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) (_ []string, err error) {
		if node, err = tx.Node(request.Msg.GetId()); err != nil {
			return nil, err
		}
		if s.fleet.node(node.ID).online() {
			return nil, nil
		}
		if err := s.checkWakeable(tx, node); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "node.wake", Node: node.Name, Message: "the host gets Wake-on-LAN packets"})
	})
	if err == nil && node.ID != "" && !s.fleet.node(node.ID).online() {
		s.startWaking(node.ID)
	}
	return connect.NewResponse(response), err
}

func (c *Controller) checkWakeable(tx *store.Tx, node store.Node) error {
	nodes, err := tx.Nodes()
	switch {
	case err != nil:
		return err
	case node.Information.NetworkCard.IsZero():
		return invalid("the node %s has no known Ethernet card, so nothing can wake it", node.Name)
	case len(c.wakeSenders(nodes, node)) == 0:
		return invalid("no node in the network of %s is connected, so nothing can wake it", node.Name)
	}
	return nil
}

// awaken wakes the host of a node that sleeps because Firekeeper let it, and waits for its agent. For every other node it
// does nothing, because a person put that host to sleep.
func (c *Controller) awaken(ctx context.Context, node store.Node) error {
	if node.Sleep.After == 0 || !c.fleet.node(node.ID).sleeping() {
		return nil
	}
	if err := c.store.Read(ctx, func(tx *store.Tx) error { return c.checkWakeable(tx, node) }); err != nil {
		return err
	}
	c.startWaking(node.ID)
	return c.awaitWake(ctx, node)
}

func (c *Controller) startWaking(nodeID string) {
	c.fleet.startWaking(nodeID)
	select {
	case c.wakeNow <- struct{}{}:
	default:
	}
}

func (c *Controller) awaitWake(ctx context.Context, node store.Node) error {
	for {
		changed := c.fleet.changed()
		state := c.fleet.node(node.ID)
		if state.online() {
			return nil
		}
		if state.wakingSince.IsZero() && state.connectivity != pb.Connectivity_CONNECTIVITY_RECOVERING {
			return connect.NewError(connect.CodeUnavailable, fmt.Errorf("the host of %s did not wake up", node.Name))
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// wakeHosts sends packets to the hosts that somebody or something needs.
func (c *Controller) wakeHosts(ctx context.Context) {
	ticker := time.NewTicker(wakeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-c.wakeNow:
		}
		if err := c.sendWakePackets(ctx); err != nil && ctx.Err() == nil {
			c.log.Error("cannot wake the hosts that sleep", "error", err)
		}
	}
}

func (c *Controller) sendWakePackets(ctx context.Context) error {
	var nodes []store.Node
	err := c.store.Read(ctx, func(tx *store.Tx) (err error) {
		if nodes, err = tx.Nodes(); err != nil {
			return err
		}
		for _, node := range nodes {
			if node.Sleep.After == 0 || !c.fleet.node(node.ID).sleeping() || c.fleet.tests(node.ID) {
				continue
			}
			waits, err := workWaits(tx, node)
			if err != nil {
				return err
			}
			if waits {
				c.fleet.startWaking(node.ID)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, node := range nodes {
		since := c.fleet.node(node.ID).wakingSince
		if since.IsZero() {
			continue
		}
		if time.Since(since) > c.configuration.sleepTimes().Wake {
			c.fleet.giveUpWaking(node.ID)
			c.nodeEvent(ctx, node.ID, store.Event{Kind: "node.wake_failed", Severity: store.SeverityError, Message: "the host did not wake up. Switch it on"})
			continue
		}
		packet := &pb.SendWakePacket{NetworkCard: wire.FromNetworkCard(node.Information.NetworkCard)}
		for _, sender := range c.wakeSenders(nodes, node) {
			if err := c.fleet.send(sender.ID, &pb.SessionResponse{Message: &pb.SessionResponse_SendWakePacket{SendWakePacket: packet}}); err != nil {
				c.log.Warn("a node cannot send a Wake-on-LAN packet", "node", sender.Name, "error", err)
			}
		}
	}
	return nil
}

// workWaits reports whether a node must do something that it does not know yet.
func workWaits(tx *store.Tx, node store.Node) (bool, error) {
	workloads, err := tx.NodeWorkloads(node.ID)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(workloads, func(workload store.Workload) bool {
		return workload.Status.AcceptedGeneration < workload.Intent.Generation
	}) {
		return true, nil
	}
	requests, err := tx.BackupRequests()
	return slices.ContainsFunc(requests, func(request store.BackupRequest) bool {
		return request.NodeID == node.ID && request.FinishedAt.IsZero()
	}), err
}

// TestWake starts a test. The loop runWakeTests carries it out, because it takes longer than a call.
func (s nodeService) TestWake(ctx context.Context, request *connect.Request[pb.TestWakeRequest]) (*connect.Response[pb.TestWakeResponse], error) {
	response := &pb.TestWakeResponse{}
	var node store.Node
	started := false
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) (_ []string, err error) {
		if node, err = tx.Node(request.Msg.GetId()); err != nil {
			return nil, err
		}
		if !s.fleet.node(node.ID).online() {
			return nil, invalid("the node %s is not connected", node.Name)
		}
		obstacles, err := s.wakeObstacles(tx, node)
		if err != nil {
			return nil, err
		}
		if len(obstacles) > 0 {
			return nil, invalid("the host of %s cannot sleep: %s", node.Name, obstacles[0])
		}
		if started = s.fleet.startTest(node.ID); !started {
			return nil, invalid("a wake test already runs")
		}
		return nil, tx.AddEvent(store.Event{Kind: "node.wake_test", Severity: store.SeverityWarning, Node: node.Name, Message: "the host goes to sleep for a wake test"})
	})
	switch {
	case !started:
	case err != nil:
		s.fleet.endTest()
	default:
		s.wakeTests <- node // only one test runs, so there is room
	}
	return connect.NewResponse(response), err
}

func (c *Controller) runWakeTests(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case node := <-c.wakeTests:
			took, err := c.testWake(ctx, node)
			if ctx.Err() != nil {
				return
			}
			c.saveWakeTest(ctx, node, took, err)
		}
	}
}

func (c *Controller) saveWakeTest(ctx context.Context, node store.Node, took time.Duration, problem error) {
	test := model.WakeTest{At: time.Now(), Took: took, Card: node.Information.NetworkCard}
	event := store.Event{Kind: "node.wake_test", Message: fmt.Sprintf("the wake test passed. The host was back after %s", took.Round(100*time.Millisecond))}
	if problem != nil {
		test.Problem = problem.Error()
		event.Severity, event.Message = store.SeverityError, "the wake test failed: "+test.Problem
	}
	if err := c.store.Write(ctx, actorController, func(tx *store.Tx) error { return tx.SaveWakeTest(node.ID, test) }); err != nil {
		c.log.Error("cannot save a wake test", "node", node.Name, "error", err)
	}
	c.fleet.endTest()
	c.nodeEvent(ctx, node.ID, event)
}

// testWake suspends the host and measures how long it needs after the first packet.
func (c *Controller) testWake(ctx context.Context, node store.Node) (took time.Duration, err error) {
	if err := c.suspend(ctx, node); err != nil {
		return 0, err
	}
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(c.configuration.sleepTimes().TestPause):
	}
	if !c.fleet.node(node.ID).sleeping() {
		return 0, errors.New("the host woke up before the first packet. Its journal can name the reason")
	}
	started := time.Now()
	c.startWaking(node.ID)
	if err := c.awaitWake(ctx, node); err != nil {
		return 0, errors.New("no packet woke the host. Its clock wakes it 3 minutes after the start of the test. Turn on Wake-on-LAN in its firmware, and connect it with a cable")
	}
	return time.Since(started), nil
}

func (c *Controller) suspend(ctx context.Context, node store.Node) error {
	if err := c.fleet.send(node.ID, &pb.SessionResponse{Message: &pb.SessionResponse_SuspendHost{SuspendHost: &pb.SuspendHost{}}}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, suspendTimeout)
	defer cancel()
	for {
		changed := c.fleet.changed()
		if c.fleet.node(node.ID).sleeping() {
			return nil
		}
		if problem := c.fleet.suspendProblem(); problem != "" {
			return errors.New(problem)
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return errors.New("the host did not begin to sleep")
		}
	}
}
