package tests

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/observe"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

const testFilesystem = "0b0e6a4c-7f3e-4c53-9d0a-0a1b2c3d4e5f"

func (d device) backups() pbconnect.BackupServiceClient {
	return pbconnect.NewBackupServiceClient(d.http, remote.URL)
}

// backupNode is a node whose agent can start again.
type backupNode struct {
	directory  string
	containers *fake.Containers
	observed   []*observe.Runtime
	stop       func()
}

type backupCluster struct {
	*cluster
	arch, nas *backupNode
	// data is the volume, and target the directory for backups on nas.
	data, target string
}

// newBackupCluster runs the stack notes on arch, with a target on nas.
func newBackupCluster(t *testing.T, observed ...*observe.Runtime) *backupCluster {
	c := &backupCluster{cluster: newCluster(t), data: t.TempDir(), target: t.TempDir()}
	c.arch, c.nas = c.backupNode("arch", observed...), c.backupNode("nas")
	c.setTarget("nas", c.target)
	c.waitFor("the address of nas", func() bool { return len(c.waitForNode("nas", pb.Connectivity_CONNECTIVITY_ONLINE).GetAddresses()) > 0 })
	c.write("first")
	return c
}

func (c *backupCluster) backupNode(name string, observed ...*observe.Runtime) *backupNode {
	c.Helper()
	// The path of the socket for the helper has a limit of about 100 characters.
	directory, err := os.MkdirTemp("/tmp", "fk")
	if err != nil {
		c.Fatal(err)
	}
	c.Cleanup(func() { os.RemoveAll(directory) })
	node := &backupNode{directory: filepath.Join(directory, "agent"), containers: fake.New(), observed: observed}
	c.enroll(name, node.directory)
	c.start(node)
	return node
}

func (c *backupCluster) start(node *backupNode) {
	if err := os.MkdirAll(node.volumes(), 0o700); err != nil {
		c.Fatal(err)
	}
	node.stop = c.startAgent(node.directory, node.containers, func(options *agent.Options) {
		options.Filesystem = func(string) (string, error) { return testFilesystem, nil }
		options.VolumeDirectory, options.Observed = node.volumes(), node.observed
	})
}

func (n *backupNode) volumes() string { return n.directory + "-volumes" }

func (c *backupCluster) setTarget(node, directory string) {
	c.Helper()
	_, err := c.admin.backups().SetBackupTarget(c.Context(), connect.NewRequest(&pb.SetBackupTargetRequest{Change: change(), Target: &pb.BackupTarget{
		Name: "disk", Place: &pb.BackupTarget_Directory{Directory: &pb.DirectoryTarget{Node: node, Directory: directory, FilesystemUuid: testFilesystem}},
	}}))
	if err != nil {
		c.Fatal(err)
	}
}

func (c *backupCluster) write(text string) {
	c.Helper()
	if err := os.WriteFile(filepath.Join(c.data, "note"), []byte(text), 0o600); err != nil {
		c.Fatal(err)
	}
}

func (c *backupCluster) wantFile(path, want string) {
	c.Helper()
	if content, err := os.ReadFile(path); string(content) != want {
		c.Errorf("%s has %q, want %q (%v)", path, content, want, err)
	}
}

func (c *backupCluster) applyNotes(backup, dump string) *pb.ApplyResponse {
	c.Helper()
	text := "apiVersion: firekeeper/v1\nkind: Stack\nname: notes\nnode: arch\n" + backup +
		"volumes:\n  data: { directory: " + c.data + ", filesystem: " + testFilesystem + " }\n" +
		"workloads:\n  web:\n" + dump + "    container:\n      image: docker.io/library/web:1\n      memory: 64Mi\n" +
		"      mounts:\n        - { volume: data, path: /data }\n"
	response, err := c.apply(c.admin, text)
	if err != nil {
		c.Fatal(err)
	}
	return response
}

// applyApps creates a second stack with backups on arch.
func (c *backupCluster) applyApps(backup, image string) {
	c.Helper()
	_, err := c.apply(c.admin, "apiVersion: firekeeper/v1\nkind: Stack\nname: apps\nnode: arch\nbackup: "+backup+"\n"+
		"volumes:\n  data: { directory: "+c.T.TempDir()+", filesystem: "+testFilesystem+" }\n"+
		"workloads:\n  web:\n    container:\n      "+image+"\n      memory: 64Mi\n      mounts:\n        - { volume: data, path: /data }\n")
	if err != nil {
		c.Fatal(err)
	}
}

func (c *backupCluster) state() *pb.StackBackups { return c.stateOf("notes") }

func (c *backupCluster) stateOf(name string) *pb.StackBackups {
	c.Helper()
	response, err := c.admin.backups().ListBackups(c.Context(), connect.NewRequest(&pb.ListBackupsRequest{}))
	if err != nil {
		c.Fatal(err)
	}
	for _, stack := range response.Msg.GetStacks() {
		if stack.GetStack() == name {
			return stack
		}
	}
	c.Fatal("the stack " + name + " is missing")
	return nil
}

func (c *backupCluster) waitForBackups(count int) *pb.StackBackups {
	c.Helper()
	var state *pb.StackBackups
	c.waitLonger("backups of notes", func() bool {
		state = c.state()
		return len(state.GetBackups()) == count && state.GetRunning() != pb.BackupAction_BACKUP_ACTION_BACKUP
	})
	return state
}

// finish waits for the end of a request and returns its error.
func (c *backupCluster) finish(id string, err error) string {
	c.Helper()
	if err != nil {
		c.Fatal(err)
	}
	var request *pb.BackupRequest
	c.waitLonger("the end of a request", func() bool {
		request = c.state().GetRequest()
		return request.GetId() == id && request.GetFinishedAt() != nil
	})
	return request.GetError()
}

func (c *backupCluster) backup() string {
	c.Helper()
	response, err := c.admin.backups().StartBackup(c.Context(), connect.NewRequest(&pb.StartBackupRequest{Change: change(), Stack: "notes"}))
	if err != nil {
		c.Fatal(err)
	}
	return c.finish(response.Msg.GetRequestId(), nil)
}

func (c *backupCluster) startRestore(id string) string {
	c.Helper()
	response, err := c.admin.backups().RestoreBackup(c.Context(), connect.NewRequest(&pb.RestoreBackupRequest{Change: change(), Stack: "notes", BackupId: id}))
	if err != nil {
		c.Fatal(err)
	}
	return response.Msg.GetRequestId()
}

func (c *backupCluster) extract(id, node, directory string) string {
	c.Helper()
	response, err := c.admin.backups().ExtractBackup(c.Context(), connect.NewRequest(&pb.ExtractBackupRequest{Change: change(), Stack: "notes", BackupId: id, Node: node, Directory: directory}))
	if err != nil {
		c.Fatal(err)
	}
	return c.finish(response.Msg.GetRequestId(), nil)
}

func (c *backupCluster) replaced() []string {
	c.Helper()
	found, err := filepath.Glob(filepath.Join(c.data, ".firekeeper-*"))
	if err != nil {
		c.Fatal(err)
	}
	return found
}

func (c *backupCluster) checkRules() {
	c.Helper()
	for _, node := range []*backupNode{c.arch, c.nas} {
		if violations := node.containers.Violations(); len(violations) > 0 {
			c.Errorf("violations: %s", strings.Join(violations, "\n"))
		}
	}
}

func TestBackupAndRestore(t *testing.T) {
	c := newBackupCluster(t)
	if state := c.applyNotes("", ""); len(state.GetJobIds()) != 1 {
		t.Fatalf("apply: %v", state)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	if state := c.state(); state.GetTarget() != "" || len(state.GetVolumes()) != 1 {
		t.Errorf("a stack without backups: %v", state)
	}

	// The change replaces no container, and the first backup starts at once.
	if state := c.applyNotes("backup: { target: disk }\n", "    backup: { dump: [dump] }\n"); len(state.GetJobIds()) != 0 {
		t.Errorf("the change of the backups made jobs: %v", state)
	}
	first := c.waitForBackups(1)
	if backup := first.GetBackups()[0]; first.GetError() != "" || backup.GetFiles() != 3 || len(backup.GetVolumes()) != 1 || len(backup.GetDumps()) != 1 || first.GetNextAt() == nil {
		t.Errorf("the first backup: %v", first)
	}
	c.write("second")
	if problem := c.backup(); problem != "" {
		t.Fatal(problem)
	}
	second := c.waitForBackups(2)
	c.write("broken")

	startedAt := c.arch.containers.Of(c.workload("notes").GetId())[0].StartedAt
	if problem := c.finish(c.startRestore(second.GetBackups()[1].GetId()), nil); problem != "" {
		t.Fatal(problem)
	}
	c.wantFile(filepath.Join(c.data, "note"), "first")
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	if again := c.arch.containers.Of(c.lastID)[0].StartedAt; !again.After(startedAt) {
		t.Error("the restore did not stop the container")
	}
	c.waitFor("the replaced data", func() bool { return c.state().GetReplacedAt() != nil })
	if kept := c.replaced(); len(kept) != 1 {
		t.Errorf("the replaced data is in %v", kept)
	} else {
		c.wantFile(filepath.Join(kept[0], "note"), "broken")
	}

	discard, err := c.admin.backups().DiscardReplaced(t.Context(), connect.NewRequest(&pb.DiscardReplacedRequest{Change: change(), Stack: "notes"}))
	if problem := c.finish(discard.Msg.GetRequestId(), err); problem != "" {
		t.Error(problem)
	}
	c.waitFor("no replaced data", func() bool { return c.state().GetReplacedAt() == nil })
	if kept := c.replaced(); len(kept) != 0 {
		t.Errorf("not deleted: %v", kept)
	}
	c.wantFile(filepath.Join(c.data, "note"), "first")
	c.checkRules()
}

// TestBackupOnAnotherNode covers the loss of a host. The stack is gone, and its backup starts it somewhere else.
func TestBackupOnAnotherNode(t *testing.T) {
	c := newBackupCluster(t)
	c.applyNotes("backup: { target: disk }\n", "    backup: { dump: [dump] }\n")
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	backup := c.waitForBackups(1).GetBackups()[0]
	stack, err := c.admin.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: "notes"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.stacks().Remove(t.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: "notes", Revision: stack.Msg.GetStack().GetRevision()})); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the stack is gone", func() bool { return c.state().GetNode() == "" })

	directory := t.TempDir()
	if problem := c.extract(backup.GetId(), "nas", directory); problem != "" {
		t.Fatal(problem)
	}
	c.wantFile(filepath.Join(directory, "data", "note"), "first")
	c.wantFile(filepath.Join(directory, "dump_files", "web"), "a dump")
	manifest, err := os.ReadFile(filepath.Join(directory, "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, string(manifest)); err != nil {
		t.Fatalf("%v\n%s", err, manifest)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	if c.workload("notes"); len(c.nas.containers.Of(c.lastID)) != 1 {
		t.Error("the app does not run on the other node")
	}
	if problem := c.extract(backup.GetId(), "arch", directory); !strings.Contains(problem, "not empty") {
		t.Errorf("an extract into a used directory: %q", problem)
	}
	c.checkRules()
}

// TestLostNode moves an app to another node after its host is gone.
func TestLostNode(t *testing.T) {
	c := newBackupCluster(t)
	c.applyNotes("backup: { target: disk }\n", "")
	backup := c.waitForBackups(1).GetBackups()[0]
	remove := func(node string, stacks int32) error {
		_, err := c.admin.nodes().Remove(t.Context(), connect.NewRequest(&pb.NodeServiceRemoveRequest{Change: change(), Id: node, Stacks: stacks}))
		return err
	}
	wantCode(t, "a node with a target", remove("nas", 0), connect.CodeInvalidArgument)
	c.arch.stop()
	wantCode(t, "a node that was just there", remove("arch", 1), connect.CodeInvalidArgument)
	c.stop()
	c.startController()
	wantCode(t, "a stack that the caller does not know", remove("arch", 0), connect.CodeInvalidArgument)
	if output, err := c.commandLine(pb.Role_ROLE_ADMIN).command("node", "remove", "arch", "--lost", "--yes").CombinedOutput(); err != nil || !strings.Contains(string(output), "its stacks: notes") {
		t.Fatalf("%v: %s", err, output)
	}
	if c.eventText("stack.lost") == "" {
		t.Error("no event names the forgotten stack")
	}
	c.start(c.arch)

	directory := t.TempDir()
	if problem := c.extract(backup.GetId(), "nas", directory); problem != "" {
		t.Fatal(problem)
	}
	manifest, err := os.ReadFile(filepath.Join(directory, "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, string(manifest)); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	c.waitForBackups(2)
	if len(c.nas.containers.Of(c.lastID)) != 1 {
		t.Error("the app does not run on the other node")
	}
	if _, err := c.admin.nodes().Get(t.Context(), connect.NewRequest(&pb.NodeServiceGetRequest{Id: "arch"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("the lost node came back: %v", err)
	}
	c.checkRules()
}

// TestRestoreSurvivesTheAgent ends the agent between the copy and the moves, and after them.
func TestRestoreSurvivesTheAgent(t *testing.T) {
	for name, fault := range map[string]fake.Outcome{"before the moves": {Refuse: true}, "after the moves": {LoseReply: true}} {
		t.Run(name, func(t *testing.T) {
			c := newBackupCluster(t)
			c.applyNotes("backup: { target: disk, check: false }\n", "") // a check has helpers too
			c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
			backup := c.waitForBackups(1).GetBackups()[0]
			c.write("newer")

			// The helper of the swap is the second one.
			helpers, failed := 0, make(chan struct{}, 1)
			c.arch.containers.SetPlan(func(call string) (outcome fake.Outcome) {
				if call != "helper" {
					return outcome
				}
				if helpers++; helpers == 2 {
					failed <- struct{}{}
					return fault
				}
				return outcome
			})
			request := c.startRestore(backup.GetId())
			<-failed
			id := c.lastID
			c.waitFor("the end of the container", func() bool {
				instances := c.arch.containers.Of(id)
				return len(instances) == 1 && instances[0].State != "RUNNING"
			})
			c.arch.stop()
			c.arch.containers.SetPlan(nil)
			c.start(c.arch)
			if problem := c.finish(request, nil); problem != "" {
				t.Fatal(problem)
			}
			c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
			c.wantFile(filepath.Join(c.data, "note"), "first")
			if kept := c.replaced(); len(kept) != 1 {
				t.Errorf("the replaced data is in %v", kept)
			} else {
				c.wantFile(filepath.Join(kept[0], "note"), "newer")
			}
			c.checkRules()
		})
	}
}

// TestStuckRestoreDelaysNoOther takes the disk away between the copy and the moves.
func TestStuckRestoreDelaysNoOther(t *testing.T) {
	c := newBackupCluster(t)
	c.applyNotes("backup: { target: disk, check: false }\n", "")
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	backup := c.waitForBackups(1).GetBackups()[0]
	c.applyApps("{ target: disk, check: false }", "image: docker.io/library/web:1")
	c.waitLonger("the first backup of apps", func() bool { return len(c.stateOf("apps").GetBackups()) == 1 })

	// The helper of the swap is the second one.
	var away atomic.Bool
	helpers, failed := 0, make(chan struct{}, 1)
	c.arch.containers.SetPlan(func(call string) (outcome fake.Outcome) {
		if call != "helper" {
			return outcome
		}
		if helpers++; helpers >= 2 && !away.Load() {
			select {
			case failed <- struct{}{}:
			default:
			}
			outcome.Refuse = true
		}
		return outcome
	})
	request := c.startRestore(backup.GetId())
	<-failed
	if err := os.Rename(c.data, c.data+"-away"); err != nil {
		t.Fatal(err)
	}
	away.Store(true)
	if _, err := c.admin.backups().StartBackup(t.Context(), connect.NewRequest(&pb.StartBackupRequest{Change: change(), Stack: "apps"})); err != nil {
		t.Fatal(err)
	}
	c.waitLonger("the second backup of apps", func() bool { return len(c.stateOf("apps").GetBackups()) == 2 })
	if c.state().GetRequest().GetFinishedAt() != nil {
		t.Error("the restore of notes ended")
	}

	c.arch.stop()
	if err := os.Rename(c.data+"-away", c.data); err != nil {
		t.Fatal(err)
	}
	c.start(c.arch)
	if problem := c.finish(request, nil); problem != "" {
		t.Fatal(problem)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	c.checkRules()
}

// TestBackupWithoutTheController also checks that the node with the target refuses everyone else.
func TestBackupWithoutTheController(t *testing.T) {
	c := newBackupCluster(t)
	c.applyNotes("backup: { target: disk }\n", "")
	c.waitForBackups(1)
	c.arch.containers.SetPlan(func(call string) (outcome fake.Outcome) {
		if call == "helper" {
			outcome.Delay = 2 * time.Second
		}
		return outcome
	})
	response, err := c.admin.backups().StartBackup(t.Context(), connect.NewRequest(&pb.StartBackupRequest{Change: change(), Stack: "notes"}))
	if err != nil {
		t.Fatal(err)
	}
	c.waitFor("the start", func() bool { return c.state().GetRunning() == pb.BackupAction_BACKUP_ACTION_BACKUP })
	_, err = c.admin.backups().StartBackup(t.Context(), connect.NewRequest(&pb.StartBackupRequest{Change: change(), Stack: "notes"}))
	wantCode(t, "a second request", err, connect.CodeFailedPrecondition)
	c.stop()
	time.Sleep(4 * time.Second)
	c.startController()
	if problem := c.finish(response.Msg.GetRequestId(), nil); problem != "" {
		t.Error(problem)
	}
	c.waitForBackups(2)

	repositories, err := os.ReadDir(c.target)
	if err != nil || len(repositories) != 1 {
		t.Fatalf("the target has %v, %v", repositories, err)
	}
	node, err := c.admin.nodes().Get(t.Context(), connect.NewRequest(&pb.NodeServiceGetRequest{Id: "nas"}))
	if err != nil {
		t.Fatal(err)
	}
	keeper, err := identity.LoadKey(filepath.Join(c.nas.directory, "agent.key"))
	if err != nil {
		t.Fatal(err)
	}
	open := func(key identity.Key, repository string) error {
		connection, err := tunnel.OpenBackup(t.Context(), key, tunnel.Node{Key: keeper.Public(), Addresses: node.Msg.GetNode().GetAddresses()}, repository)
		if err == nil {
			connection.Close()
		}
		return err
	}
	user, err := identity.LoadKey(filepath.Join(c.arch.directory, "agent.key"))
	if err != nil {
		t.Fatal(err)
	}
	path := repositories[0].Name()
	if err := open(user, path); err != nil {
		t.Errorf("the node of the stack: %v", err)
	}
	for name, err := range map[string]error{"another key": open(newKey(t), path), "the node itself": open(keeper, path), "another repository": open(user, "other")} {
		if err == nil {
			t.Errorf("%s can open the repository", name)
		}
	}
}

func TestBackupReportsProblems(t *testing.T) {
	c := newBackupCluster(t)
	c.applyNotes("backup: { target: disk }\n", "    backup: { dump: [exit, \"3\"] }\n")
	c.waitFor("a failure", func() bool { return strings.Contains(c.state().GetError(), "status 3: wrong") })
	if state := c.state(); len(state.GetBackups()) != 0 {
		t.Errorf("a failed dump is a backup: %v", state)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)

	c.applyNotes("backup: { target: disk }\n", "")
	// The corrected plan does not wait for an hour.
	c.waitForBackups(1)
	c.nas.stop()
	if problem := c.backup(); !strings.HasPrefix(problem, "the target cannot be used: the node does not answer") {
		t.Errorf("a backup without its target: %q", problem)
	}
	c.start(c.nas)
	c.waitForNode("nas", pb.Connectivity_CONNECTIVITY_ONLINE)
	if problem := c.backup(); problem != "" {
		t.Errorf("the target is back: %s", problem)
	}
	if state := c.waitForBackups(2); state.GetError() != "" {
		t.Errorf("the old problem stays: %v", state)
	}
	_, err := c.admin.backups().RemoveBackupTarget(t.Context(), connect.NewRequest(&pb.RemoveBackupTargetRequest{Change: change(), Name: "disk", Repositories: 1}))
	wantCode(t, "remove a target in use", err, connect.CodeInvalidArgument)
	c.applyNotes("", "")
	_, err = c.admin.backups().RemoveBackupTarget(t.Context(), connect.NewRequest(&pb.RemoveBackupTargetRequest{Change: change(), Name: "disk"}))
	wantCode(t, "remove a target with backups", err, connect.CodeFailedPrecondition)
	if _, err = c.admin.backups().RemoveBackupTarget(t.Context(), connect.NewRequest(&pb.RemoveBackupTargetRequest{Change: change(), Name: "disk", Repositories: 1})); err != nil {
		t.Error(err)
	}
	c.checkRules()
}
