package tests

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/remote"
)

func (d device) secrets() pbconnect.SecretServiceClient {
	return pbconnect.NewSecretServiceClient(d.http, remote.URL)
}

func (d device) events() pbconnect.EventServiceClient {
	return pbconnect.NewEventServiceClient(d.http, remote.URL)
}

// running applies a stack and waits for it.
func (c *cluster) running(stack string) *pb.Workload {
	c.Helper()
	if _, err := c.apply(c.admin, manifestOf(stack, "arch", "web:1")); err != nil {
		c.Fatal(err)
	}
	c.waitForSummary(stack, pb.Summary_SUMMARY_RUNNING)
	return c.workload(stack)
}

func TestWatchFromAnEmptyLog(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	if past, err := c.admin.events().List(t.Context(), connect.NewRequest(&pb.EventServiceListRequest{})); err != nil || len(past.Msg.GetEvents()) != 0 {
		t.Fatalf("a new cluster has the events %v, %v", past.Msg.GetEvents(), err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	stream, err := c.admin.events().Watch(ctx, connect.NewRequest(&pb.WatchRequest{}))
	if err != nil || !stream.Receive() {
		t.Fatalf("the watch does not start: %v, %v", err, stream.Err())
	}
	c.addNode("arch")
	for stream.Msg().GetEvent() == nil {
		if !stream.Receive() {
			t.Fatalf("no event arrived: %v", stream.Err())
		}
	}
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
}

func target(workload *pb.Workload) *pb.Target {
	return &pb.Target{WorkloadId: workload.GetId(), ExpectedGeneration: workload.GetGeneration()}
}

// TestAbsentWorkloadKeepsItsVolume checks that the saved stack still describes a workload that the manifest leaves out.
func TestAbsentWorkloadKeepsItsVolume(t *testing.T) {
	c := newCluster(t)
	c.addNode("arch")
	const uuid = "0b0e6a4c-7f3e-4c53-9d0a-0a1b2c3d4e5f"
	first := strings.NewReplacer("workloads:", "volumes:\n  data: { directory: /srv/data, filesystem: "+uuid+" }\n  unused: { directory: /srv/unused, filesystem: "+uuid+" }\nworkloads:",
		"64Mi }", "64Mi, mounts: [{ volume: data, path: /data }] }").Replace(manifestOf("notes", "arch", "web:1"))
	if _, err := c.apply(c.admin, first); err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, strings.Replace(manifestOf("notes", "arch", "web:1"), "  web:", "  other:", 1)); err != nil {
		t.Fatal(err)
	}
	exported, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "notes"}))
	if err != nil {
		t.Fatal(err)
	}
	if text := exported.Msg.GetManifest(); !strings.Contains(text, "/srv/data") || strings.Contains(text, "/srv/unused") {
		t.Errorf("the volumes of the stack: %s", text)
	}
	// The export is a complete manifest, and it changes nothing.
	plan, err := c.admin.stacks().Plan(t.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: exported.Msg.GetManifest()}))
	if err != nil {
		t.Fatal(err)
	}
	for _, workload := range plan.Msg.GetStacks()[0].GetWorkloads() {
		if workload.GetChange() != pb.PlannedChange_PLANNED_CHANGE_NONE {
			t.Errorf("the export changes %v", workload)
		}
	}
}

func TestAbsentWorkloadStays(t *testing.T) {
	c := newCluster(t)
	containers, _ := c.addNode("arch")
	first := c.running("notes")
	text := strings.Replace(manifestOf("notes", "arch", "web:1"), "  web:", "  other:", 1)
	if _, err := c.apply(c.admin, text); err != nil {
		t.Fatal(err)
	}
	c.waitFor("both workloads run", func() bool {
		workloads := c.stack("notes").GetWorkloads()
		return len(workloads) == 2 && workloads[0].GetSummary() == pb.Summary_SUMMARY_RUNNING && workloads[1].GetSummary() == pb.Summary_SUMMARY_RUNNING
	})
	if running := containers.Of(first.GetId()); len(running) != 1 || running[0].Generation != 1 {
		t.Errorf("the absent workload changed: %+v", running)
	}
}

func TestMaintenanceHold(t *testing.T) {
	c := newCluster(t)
	containers, _ := c.addNode("arch")
	workload := c.running("notes")
	setHold := func(hold bool) {
		t.Helper()
		if _, err := c.admin.nodes().SetHold(t.Context(), connect.NewRequest(&pb.SetHoldRequest{Id: "arch", Hold: hold})); err != nil {
			t.Fatal(err)
		}
	}
	setHold(true)
	if node := c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE); node.GetReady() || node.GetReasons()[0] != "MAINTENANCE" {
		t.Errorf("node: %v", node)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	containers.Crash(workload.GetId())
	c.waitFor("the crash is visible", func() bool { return c.workload("notes").GetStatus().GetReason() == "MAINTENANCE" })
	calls := len(containers.Calls())
	if _, err := c.admin.workloads().Restart(t.Context(), connect.NewRequest(&pb.RestartRequest{Change: change(), Targets: []*pb.Target{target(workload)}})); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the agent accepts the new generation", func() bool { return c.workload("notes").GetStatus().GetAcceptedGeneration() == 2 })
	if now := len(containers.Calls()); now != calls {
		t.Errorf("%d calls during the hold", now-calls)
	}
	setHold(false)
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
}

func TestForcedStop(t *testing.T) {
	c := newCluster(t)
	containers, _ := c.addNode("arch")
	workload := c.running("notes")
	containers.SetIgnoreStop(workload.GetId())
	operator := c.deviceWith(pb.Role_ROLE_OPERATOR)
	_, err := operator.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(workload)}, Force: true}))
	wantCode(t, "a forced stop by an operator", err, connect.CodePermissionDenied)
	if _, err := operator.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(workload)}})); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the agent waits for the container", func() bool { return c.workload("notes").GetStatus().GetReason() == "STOPPING" })
	containers.AllowForce(workload.GetId())
	if _, err := c.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(c.workload("notes"))}, Force: true})); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_STOPPED)
	if violations := containers.Violations(); len(violations) > 0 {
		t.Error(violations)
	}
}

// TestForcedStopOfARemoval lets the container ignore the request of the removal. Only the forced stop can end it then.
func TestForcedStopOfARemoval(t *testing.T) {
	c := newCluster(t)
	containers, _ := c.addNode("arch")
	workload := c.running("notes")
	containers.SetIgnoreStop(workload.GetId())
	if _, err := c.admin.stacks().Remove(t.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: "notes", Revision: c.stack("notes").GetRevision()})); err != nil {
		t.Fatal(err)
	}
	stop := func(force bool) error {
		_, err := c.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(c.workload("notes"))}, Force: force}))
		return err
	}
	wantCode(t, "a normal stop during the removal", stop(false), connect.CodeInvalidArgument)
	containers.AllowForce(workload.GetId())
	if err := stop(true); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the end of the removal", func() bool { return len(containers.Of(workload.GetId())) == 0 })
	if violations := containers.Violations(); len(violations) > 0 {
		t.Error(violations)
	}
}

func TestLogs(t *testing.T) {
	c := newCluster(t)
	_, stopAgent := c.addNode("arch")
	workload := c.running("notes")
	read := func(from device, follow bool) (stdout, stderr string, err error) {
		stream, err := from.workloads().StreamLogs(t.Context(), connect.NewRequest(&pb.StreamLogsRequest{WorkloadId: workload.GetId(), Tail: 3, Follow: follow}))
		if err != nil {
			return "", "", err
		}
		defer stream.Close()
		for stream.Receive() {
			if stream.Msg().GetStderr() {
				stderr += string(stream.Msg().GetData())
			} else {
				stdout += string(stream.Msg().GetData())
			}
			if follow && stderr != "" {
				stopAgent()
			}
		}
		return stdout, stderr, stream.Err()
	}
	for range 6 { // more than the limit of open streams
		if stdout, stderr, err := read(c.admin, false); err != nil || strings.Count(stdout, "\n") != 3 || stderr != "a warning\n" {
			t.Fatalf("logs: %q, %q, %v", stdout, stderr, err)
		}
	}
	_, _, err := read(c.deviceWith(pb.Role_ROLE_VIEWER), false)
	wantCode(t, "a viewer", err, connect.CodePermissionDenied)
	_, _, err = read(c.admin, true)
	wantCode(t, "a node that disconnects", err, connect.CodeUnavailable)
}

// TestSecretStaysSecret searches the output of the controller and the agent.
func TestSecretStaysSecret(t *testing.T) {
	const value, second = "canary-4f1b9c", "canary-77aa01"
	c := newCluster(t)
	log := c.captureLog()
	containers, _ := c.addNode("arch")
	set := func(value string) {
		t.Helper()
		if _, err := c.admin.secrets().Set(t.Context(), connect.NewRequest(&pb.SetRequest{Change: change(), Name: "key", Value: []byte(value)})); err != nil {
			t.Fatal(err)
		}
	}
	set(value)
	text := manifestOf("notes", "arch", "web:1")
	text = strings.Replace(text, "memory: 64Mi }", "memory: 64Mi, env: { KEY: { secret: key } }, mounts: [{ secret: key, path: /run/key }] }", 1)
	if _, err := c.apply(c.admin, text); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	workload := c.workload("notes")
	if got := containers.Environment(workload.GetId()); got["KEY"] != value {
		t.Fatalf("the container got %q", got)
	}
	if workload.GetSecretChanged() {
		t.Error("a restart is needed before a change")
	}
	set(second)
	c.waitFor("a restart is needed", func() bool { return c.workload("notes").GetSecretChanged() })
	if _, err := c.admin.workloads().Restart(t.Context(), connect.NewRequest(&pb.RestartRequest{Change: change(), Targets: []*pb.Target{target(workload)}})); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the new value arrives", func() bool {
		return containers.Environment(workload.GetId())["KEY"] == second && !c.workload("notes").GetSecretChanged()
	})
	_, err := c.admin.secrets().Remove(t.Context(), connect.NewRequest(&pb.SecretServiceRemoveRequest{Change: change(), Name: "key"}))
	wantCode(t, "removal of a used secret", err, connect.CodeInvalidArgument)

	seen := map[string]string{"log": log.String()}
	add := func(name string, message proto.Message, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		seen[name] = protojson.Format(message)
	}
	exported, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "notes"}))
	add("export", exported.Msg, err)
	shown, err := c.admin.workloads().Get(t.Context(), connect.NewRequest(&pb.WorkloadServiceGetRequest{Id: workload.GetId()}))
	add("workload", shown.Msg, err)
	secrets, err := c.admin.secrets().List(t.Context(), connect.NewRequest(&pb.SecretServiceListRequest{}))
	add("secrets", secrets.Msg, err)
	events, err := c.admin.events().List(t.Context(), connect.NewRequest(&pb.EventServiceListRequest{}))
	add("events", events.Msg, err)
	jobs, err := c.admin.jobs().List(t.Context(), connect.NewRequest(&pb.JobServiceListRequest{}))
	add("jobs", jobs.Msg, err)
	filepath.WalkDir(c.configuration.Directory, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			content, _ := os.ReadFile(path)
			seen["file "+entry.Name()] = string(content)
		}
		return err
	})
	if len(seen) < 8 {
		t.Errorf("only %d places were searched", len(seen))
	}
	for place, content := range seen {
		if strings.Contains(content, "canary") || strings.Contains(content, "Y2FuYXJ5") {
			t.Errorf("%s contains the secret", place)
		}
	}
}

// TestImageVolume warns before data outside a volume of the stack is left behind.
func TestImageVolume(t *testing.T) {
	c := newCluster(t)
	containers, _ := c.addNode("arch")
	containers.SetImageVolumes("/data")
	c.running("notes")
	if warning := c.workload("notes").GetWarning(); !strings.Contains(warning, "The image keeps data in /data,") {
		t.Errorf("the warning is %q", warning)
	}
	plan := func(image string) []string {
		response, err := c.admin.stacks().Plan(t.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: manifestOf("notes", "arch", image)}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.GetStacks()[0].GetWarnings()
	}
	if warnings := plan("web:1"); len(warnings) != 0 {
		t.Errorf("no change, but %q", warnings)
	}
	if warnings := plan("web:2"); len(warnings) != 1 || !strings.Contains(warnings[0], "the container of web keeps data in /data") {
		t.Errorf("the plan warns %q", warnings)
	}
	containers.SetImageVolumes()
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "web:2")); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the warning ends with the new container", func() bool {
		workload := c.workload("notes")
		return workload.GetSummary() == pb.Summary_SUMMARY_RUNNING && workload.GetWarning() == ""
	})
}
