package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// movable is a cluster with the stack notes on arch and an empty node attic.
type movable struct {
	*backupCluster
	attic *backupNode
	id    string
}

func newMovable(t *testing.T) *movable {
	c := &movable{backupCluster: newBackupCluster(t)}
	c.attic = c.backupNode("attic")
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.applyNotes("backup: { target: disk }\n", "    backup: { dump: [dump] }\n    health: { tcp: 80, interval: 1s }\n")
	c.id = c.workload("notes").GetId()
	c.arch.containers.ServeHTTP(c.id, 200)
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	c.waitForBackups(1)
	return c
}

func (c *movable) move(from device, node string) error {
	c.Helper()
	_, err := from.stacks().StartMove(c.Context(), connect.NewRequest(&pb.StartMoveRequest{
		Change: change(), Stack: "notes", Node: node, Revision: c.stack("notes").GetRevision(),
	}))
	return err
}

// waitForMove also checks that the app never runs on two nodes.
func (c *movable) waitForMove(want pb.MoveState) *pb.Move {
	c.Helper()
	var move *pb.Move
	c.waitLonger("the move is "+want.String(), func() bool {
		if len(c.arch.containers.Of(c.id)) > 0 && len(c.attic.containers.Of(c.id)) > 0 {
			c.Fatal("both nodes have a container of the app")
		}
		move = c.stack("notes").GetMove()
		return move.GetState() == want
	})
	return move
}

// letGo ends the container on arch, which ignores the stop signal.
func (c *movable) letGo() {
	c.Helper()
	c.waitLonger("the container on arch ends", func() bool {
		c.arch.containers.Crash(c.id)
		return c.stack("notes").GetMove().GetState() != pb.MoveState_MOVE_STATE_STOPPING
	})
}

func (c *movable) wantNote(node, directory, want string) {
	c.Helper()
	if got := c.stack("notes").GetNode(); got != node {
		c.Errorf("the stack is on %s, want %s", got, node)
	}
	c.wantFile(filepath.Join(directory, "note"), want)
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
}

// TestMove takes a stack to another node and back, over a restart of the controller. The app writes until it stops.
func TestMove(t *testing.T) {
	t.Parallel()
	c := newMovable(t)
	c.attic.containers.ServeHTTP(c.id, 200)
	c.arch.containers.SetIgnoreStop(c.id)
	if err := c.move(c.admin, "attic"); err != nil {
		t.Fatal(err)
	}
	c.waitForMove(pb.MoveState_MOVE_STATE_STOPPING)
	c.write("last")
	workload := c.workload("notes")
	_, err := c.admin.workloads().Start(t.Context(), connect.NewRequest(&pb.StartRequest{Change: change(), Targets: []*pb.Target{target(workload)}}))
	wantCode(t, "a start during the move", err, connect.CodeFailedPrecondition)
	_, err = c.apply(c.admin, strings.Replace(managedVolume, "node: arch", "node: attic", 1))
	wantCode(t, "an apply during the move", err, connect.CodeFailedPrecondition)
	wantCode(t, "a second move", c.move(c.admin, "nas"), connect.CodeFailedPrecondition)
	c.stop()
	c.startController()
	c.letGo()

	moved := c.waitForMove(pb.MoveState_MOVE_STATE_SUCCEEDED)
	if len(moved.GetOldDirectories()) != 1 || moved.GetOldDirectories()[0] != c.data {
		t.Errorf("the old directories are %v", moved.GetOldDirectories())
	}
	place := filepath.Join(c.attic.volumes(), "notes", "data")
	c.wantNote("attic", place, "last")
	c.wantFile(c.data+"/note", "last")

	if err := os.WriteFile(filepath.Join(place, "note"), []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.move(c.admin, "arch"); err != nil {
		t.Fatal(err)
	}
	c.waitForMove(pb.MoveState_MOVE_STATE_SUCCEEDED)
	c.wantNote("arch", filepath.Join(c.arch.volumes(), "notes", "data"), "second")
	c.checkRules()
}

// TestForcedStopDuringMove ends an app that ignores the stop request, because the move would wait for it forever.
func TestForcedStopDuringMove(t *testing.T) {
	t.Parallel()
	c := newMovable(t)
	c.attic.containers.ServeHTTP(c.id, 200)
	c.arch.containers.SetIgnoreStop(c.id)
	if err := c.move(c.admin, "attic"); err != nil {
		t.Fatal(err)
	}
	c.waitForMove(pb.MoveState_MOVE_STATE_STOPPING)
	c.arch.containers.AllowForce(c.id)
	_, err := c.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(c.workload("notes"))}, Force: true}))
	if err != nil {
		t.Fatal(err)
	}
	c.waitForMove(pb.MoveState_MOVE_STATE_SUCCEEDED)
	c.wantNote("attic", filepath.Join(c.attic.volumes(), "notes", "data"), "first")
	c.checkRules()
}

// TestMoveReturns lets the app crash on the new node.
func TestMoveReturns(t *testing.T) {
	t.Parallel()
	c := newMovable(t)
	if err := c.move(c.admin, "attic"); err != nil {
		t.Fatal(err)
	}
	c.waitLonger("the move gives up", func() bool {
		c.attic.containers.Crash(c.id)
		return c.stack("notes").GetMove().GetState() == pb.MoveState_MOVE_STATE_FAILED
	})
	if problem := c.stack("notes").GetMove().GetError(); !strings.Contains(problem, "CRASH_LOOP") || !strings.Contains(problem, "back on arch") {
		t.Errorf("the move says %q", problem)
	}
	if left := c.attic.containers.Of(c.id); len(left) != 0 {
		t.Errorf("the new node still has %v", left)
	}
	c.wantNote("arch", c.data, "first")
	c.checkRules()
}

// TestMoveWithoutTarget loses the place of the backups after the app stopped.
func TestMoveWithoutTarget(t *testing.T) {
	t.Parallel()
	c := newMovable(t)
	c.arch.containers.SetIgnoreStop(c.id)
	if err := c.move(c.admin, "attic"); err != nil {
		t.Fatal(err)
	}
	c.waitForMove(pb.MoveState_MOVE_STATE_STOPPING)
	c.nas.stop()
	c.letGo()
	if move := c.waitForMove(pb.MoveState_MOVE_STATE_FAILED); !strings.Contains(move.GetError(), "the last backup failed") {
		t.Errorf("the move says %q", move.GetError())
	}
	c.wantNote("arch", c.data, "first")
}

func TestMoveRefusals(t *testing.T) {
	t.Parallel()
	c := newMovable(t)
	wantCode(t, "a move by an operator", c.move(c.deviceWith(pb.Role_ROLE_OPERATOR), "attic"), connect.CodePermissionDenied)
	wantCode(t, "a move to the same node", c.move(c.admin, "arch"), connect.CodeInvalidArgument)
	wantCode(t, "a move to nowhere", c.move(c.admin, "cellar"), connect.CodeInvalidArgument)
	plan, err := c.admin.stacks().PlanMove(t.Context(), connect.NewRequest(&pb.PlanMoveRequest{Stack: "notes", Node: "attic"}))
	if err != nil || plan.Msg.GetFrom() != "arch" || len(plan.Msg.GetVolumes()) != 1 {
		t.Errorf("the plan is %v, %v", plan, err)
	}
	c.applyNotes("", "")
	wantCode(t, "a move of data without backups", c.move(c.admin, "attic"), connect.CodeInvalidArgument)
	c.applyNotes("backup: { target: disk }\n", "")
	c.attic.stop()
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_STALE)
	wantCode(t, "a move to a node that is offline", c.move(c.admin, "attic"), connect.CodeInvalidArgument)
}
