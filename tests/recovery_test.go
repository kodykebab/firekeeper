package tests

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	"github.com/kodykebab/firekeeper/internal/controller"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

// recoverable is a cluster with one agent whose directory the test can use.
type recoverable struct {
	*cluster
	agentDirectory string
	containers     *fake.Containers
}

func newRecoverable(t *testing.T) *recoverable {
	c := &recoverable{cluster: newCluster(t), agentDirectory: filepath.Join(t.TempDir(), "agent"), containers: fake.New()}
	c.enroll("arch", c.agentDirectory)
	c.startAgent(c.agentDirectory, c.containers)
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	return c
}

// snapshot waits until the agent has a snapshot of the current state.
func (c *recoverable) snapshot() string {
	c.Helper()
	// A controller without a snapshot makes one when it starts.
	c.stop()
	if err := os.RemoveAll(filepath.Join(c.configuration.Directory, "snapshots")); err != nil {
		c.Fatal(err)
	}
	started := time.Now()
	c.startController()
	path := filepath.Join(c.TempDir(), "snapshot.age")
	c.waitFor("the agent has a new snapshot", func() bool {
		file, err := os.Create(path)
		if err != nil {
			c.Fatal(err)
		}
		defer file.Close()
		at, err := agent.ExportSnapshot(c.agentDirectory, file)
		return err == nil && at.After(started.Add(-time.Millisecond))
	})
	return path
}

// restore replaces the controller with one from the snapshot. Its message tells the agent the
// new address.
func (c *recoverable) restore(path string) (oldConfiguration controller.Configuration) {
	c.Helper()
	c.stop()
	oldConfiguration = c.configuration
	file, err := os.Open(path)
	if err != nil {
		c.Fatal(err)
	}
	defer file.Close()
	c.configuration = controller.Configuration{Directory: filepath.Join(c.TempDir(), "restored"), Listen: []string{c.reserveAddress()}}
	key := newKey(c.T) // the only admin device is lost too
	restored, err := controller.Restore(c.configuration.Directory, file, c.recovery, controller.Device{Name: "new", Key: key.Public(), Controller: c.controllerKey})
	if err != nil {
		c.Fatal(err)
	}
	if !restored.Key.Equal(c.controllerKey) || !slices.Equal(restored.Addresses, oldConfiguration.Listen) {
		c.Errorf("restored: %+v", restored)
	}
	c.admin = c.device(key)
	c.startController()
	return oldConfiguration
}

func (c *recoverable) recoverNode(winners map[string]pb.Winner) (*pb.RecoverResponse, error) {
	request := &pb.RecoverRequest{Id: "arch", Winners: winners}
	if winners != nil {
		request.Change = change()
	}
	response, err := c.admin.nodes().Recover(c.Context(), connect.NewRequest(request))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

func (c *recoverable) applyImage(stack, image string) string {
	c.Helper()
	if _, err := c.apply(c.admin, manifestOf(stack, "arch", image)); err != nil {
		c.Fatal(err)
	}
	c.waitForSummary(stack, pb.Summary_SUMMARY_RUNNING)
	return c.lastID
}

func (c *cluster) removeStack(stack string) {
	c.Helper()
	if _, err := c.admin.stacks().Remove(c.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: stack, Revision: c.stack(stack).GetRevision()})); err != nil {
		c.Fatal(err)
	}
	c.waitFor(stack+" is gone", func() bool {
		_, err := c.admin.stacks().Get(c.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: stack}))
		return connect.CodeOf(err) == connect.CodeNotFound
	})
}

func TestRestore(t *testing.T) {
	c := newRecoverable(t)
	same := c.applyImage("same", "web:1")
	kept := c.applyImage("kept", "web:1")
	undone := c.applyImage("undone", "web:1")
	removed := c.applyImage("removed", "web:1")
	path := c.snapshot()

	c.applyImage("kept", "web:2")
	c.applyImage("undone", "web:2")
	c.applyImage("undone", "web:3")
	c.removeStack("removed")
	added := c.applyImage("added", "web:1")
	unwanted := c.applyImage("unwanted", "web:1")
	before := c.containers.Calls()

	old := c.restore(path)
	c.waitFor("the node has a recovery hold", func() bool {
		node := c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
		return slices.Contains(node.GetReasons(), "RECOVERY_HOLD") && !node.GetReady()
	})
	_, err := c.apply(c.admin, manifestOf("same", "arch", "web:9"))
	wantCode(t, "a change during the hold", err, connect.CodeFailedPrecondition)

	// A crash of the controller does not end the recovery.
	c.stop()
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	found, err := c.recoverNode(nil)
	if err != nil {
		t.Fatal(err)
	}
	generations := map[string][2]uint64{}
	for _, difference := range found.GetDifferences() {
		generations[difference.GetWorkloadId()] = [2]uint64{difference.GetAgentGeneration(), difference.GetControllerGeneration()}
	}
	want := map[string][2]uint64{kept: {2, 1}, undone: {3, 1}, removed: {0, 1}, added: {1, 0}, unwanted: {1, 0}}
	if len(generations) != len(want) {
		t.Errorf("differences: %v", found)
	}
	for id, pair := range want {
		if generations[id] != pair {
			t.Errorf("difference of %s: got %v, want %v", id, generations[id], pair)
		}
	}
	if after := c.containers.Calls(); len(after) != len(before) {
		t.Errorf("the agent changed something during the hold: %v", after[len(before):])
	}
	_, err = c.recoverNode(map[string]pb.Winner{kept: pb.Winner_WINNER_AGENT})
	wantCode(t, "an incomplete choice", err, connect.CodeInvalidArgument)

	if _, err := c.recoverNode(map[string]pb.Winner{
		kept: pb.Winner_WINNER_AGENT, undone: pb.Winner_WINNER_CONTROLLER, removed: pb.Winner_WINNER_AGENT,
		added: pb.Winner_WINNER_AGENT, unwanted: pb.Winner_WINNER_CONTROLLER,
	}); err != nil {
		t.Fatal(err)
	}
	if node := c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE); slices.Contains(node.GetReasons(), "RECOVERY_HOLD") {
		t.Error("the answer came before the end of the hold")
	}
	for stack, expected := range map[string]struct {
		id, image  string
		generation uint64
	}{"same": {same, "web:1", 1}, "kept": {kept, "web:2", 2}, "undone": {undone, "web:1", 4}, "added": {added, "web:1", 1}} {
		c.waitFor(stack+" has the chosen version", func() bool {
			workload := c.workload(stack)
			instances := c.containers.Of(expected.id)
			return workload.GetSummary() == pb.Summary_SUMMARY_RUNNING && workload.GetGeneration() == expected.generation &&
				workload.GetImage() == "docker.io/library/"+expected.image && len(instances) == 1 &&
				instances[0].State == model.ObservedRunning && instances[0].Generation == expected.generation
		})
	}
	c.waitFor("the other workloads are gone", func() bool {
		return len(c.containers.Of(removed)) == 0 && len(c.containers.Of(unwanted)) == 0
	})
	if node := c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE); !node.GetReady() {
		t.Errorf("node: %v", node)
	}

	// The old controller comes back. The agent refuses it and changes nothing.
	c.stop()
	calls := len(c.containers.Calls())
	c.configuration = old
	c.startController()
	if err := agent.SetController(c.agentDirectory, old.Listen); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Second)
	if after := c.containers.Calls(); len(after) != calls {
		t.Errorf("the old controller changed something: %v", after[calls:])
	}
	if violations := c.containers.Violations(); len(violations) > 0 {
		t.Error(violations)
	}
}

// TestRestoreWithoutLostChanges needs no decision of a person.
func TestRestoreWithoutLostChanges(t *testing.T) {
	c := newRecoverable(t)
	c.applyImage("notes", "web:1")
	c.restore(c.snapshot())
	c.waitFor("the node is ready", func() bool { return c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE).GetReady() })
	c.applyImage("notes", "web:2")
}

// TestRestoreBeforeMove restores a snapshot from before a stack went to another node.
func TestRestoreBeforeMove(t *testing.T) {
	t.Parallel()
	c := newRecoverable(t)
	attic, _ := c.addNode("attic")
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	id := c.applyImage("notes", "web:1")
	path := c.snapshot()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	c.waitForNode("attic", pb.Connectivity_CONNECTIVITY_ONLINE)
	if _, err := c.admin.stacks().StartMove(t.Context(), connect.NewRequest(&pb.StartMoveRequest{Change: change(), Stack: "notes", Node: "attic", Revision: c.stack("notes").GetRevision()})); err != nil {
		t.Fatal(err)
	}
	c.waitLonger("the stack moved", func() bool { return c.stack("notes").GetMove().GetState() == pb.MoveState_MOVE_STATE_SUCCEEDED })

	c.restore(path)
	for _, name := range []string{"arch", "attic"} {
		c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
		if _, err := c.admin.nodes().Recover(t.Context(), connect.NewRequest(&pb.RecoverRequest{Change: change(), Id: name, Winners: map[string]pb.Winner{id: pb.Winner_WINNER_CONTROLLER}})); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	c.waitFor("only arch runs the stack", func() bool { return len(attic.Of(id)) == 0 && len(c.containers.Of(id)) == 1 })
}

func TestRestoreNeedsTheRecoveryKey(t *testing.T) {
	c := newRecoverable(t)
	content, err := os.Open(c.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	defer content.Close()
	other := newCluster(t)
	directory := filepath.Join(t.TempDir(), "restored")
	if _, err := controller.Restore(directory, content, other.recovery, controller.Device{Name: "new", Key: newKey(t).Public()}); err == nil {
		t.Error("another key opened the snapshot")
	}
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	foreign := controller.Device{Name: "new", Key: newKey(t).Public(), Controller: other.controllerKey}
	if _, err := controller.Restore(directory, content, c.recovery, foreign); err == nil || !strings.Contains(err.Error(), "another controller") {
		t.Errorf("a device of another cluster: %v", err)
	}
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Errorf("the failed restore left files: %v", err)
	}
}

// TestRestoreWithSecrets shows secrets that changed or appeared after the snapshot.
func TestRestoreWithSecrets(t *testing.T) {
	c := newRecoverable(t)
	set := func(name, value string) {
		t.Helper()
		if _, err := c.admin.secrets().Set(t.Context(), connect.NewRequest(&pb.SetRequest{Change: change(), Name: name, Value: []byte(value)})); err != nil {
			t.Fatal(err)
		}
	}
	manifest := func(secret string) string {
		return "apiVersion: firekeeper/v1\nkind: Stack\nname: notes\nnode: arch\nworkloads:\n  web:\n" +
			"    container: { image: web, memory: 8Mi, env: { OLD: { secret: old }, KEY: { secret: " + secret + " } } }\n"
	}
	set("old", "one")
	path := c.snapshot()
	set("old", "two")
	set("new", "three")
	if _, err := c.apply(c.admin, manifest("new")); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	id := c.lastID

	c.restore(path)
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	found, err := c.recoverNode(nil)
	if err != nil || !slices.Equal(found.GetOutdatedSecrets(), []string{"old"}) {
		t.Fatalf("recover: %v, %v", found, err)
	}
	keep := map[string]pb.Winner{id: pb.Winner_WINNER_AGENT}
	_, err = c.recoverNode(keep)
	wantCode(t, "a workload whose secret is lost", err, connect.CodeInvalidArgument)
	set("new", "three")
	if _, err := c.recoverNode(keep); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	if !c.workload("notes").GetSecretChanged() {
		t.Error("the container uses another value than the controller, and the view does not say so")
	}
}

// TestTakeSnapshot checks that a snapshot on request reaches the nodes.
func TestTakeSnapshot(t *testing.T) {
	t.Parallel()
	c := newRecoverable(t)
	var taken time.Time
	var content bytes.Buffer
	for range 2 {
		stream, err := c.admin.nodes().TakeSnapshot(t.Context(), connect.NewRequest(&pb.TakeSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if !stream.Receive() || !stream.Msg().GetAt().AsTime().After(taken) {
			t.Fatalf("%v, %v", stream.Msg(), stream.Err())
		}
		taken = stream.Msg().GetAt().AsTime()
		content.Reset()
		for stream.Receive() {
			content.Write(stream.Msg().GetData())
		}
		if err := stream.Err(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := controller.Restore(filepath.Join(t.TempDir(), "restored"), &content, c.recovery, controller.Device{Name: "new", Key: newKey(t).Public()}); err != nil {
		t.Errorf("the snapshot does not restore: %v", err)
	}
	operator, err := c.deviceWith(pb.Role_ROLE_OPERATOR).nodes().TakeSnapshot(t.Context(), connect.NewRequest(&pb.TakeSnapshotRequest{}))
	if err == nil {
		operator.Receive()
		err = operator.Err()
	}
	wantCode(t, "a snapshot for an operator", err, connect.CodePermissionDenied)
	c.waitLonger("the node keeps it", func() bool {
		return c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE).GetSnapshotAt().AsTime().Equal(taken)
	})
}
