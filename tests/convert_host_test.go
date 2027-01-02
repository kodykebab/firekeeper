package tests

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent/volume"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// oldStack has two containers that need each other, and data in each form that compose knows.
const oldStack = `services:
  db:
    image: %[1]s
    container_name: %[2]s-database
    command: ["sh", "-c", %[3]q]
    restart: %[4]q
    stop_grace_period: 7s
    environment: { DB_PASSWORD: hidden-password, TZ: UTC }
    volumes: ["data:/data", "./films:/films:ro", "./app.conf:/etc/app.conf:ro"]
  web:
    image: %[1]s
    command: ["sh", "-c", "n=0; until wget -qO /dev/null http://db/second; do n=$$((n+1)); [ $$n -lt 20 ] || exit 1; sleep 1; done; mkdir -p /www; echo ready > /www/index.html; exec httpd -f -h /www"]
    init: true
    restart: %[4]q
    mem_limit: 64m
    depends_on: [db]
    ports: ["127.0.0.1:%[5]d:80"]
    healthcheck: { test: ["CMD", "wget", "-qO-", "http://127.0.0.1:80/"], interval: 2s }
volumes:
  data: {}
`

// composed is a stack of compose that only this test uses.
type composed struct {
	*testing.T
	project, directory string
}

func newComposed(t *testing.T) *composed {
	socket := runtimeSocket(t)
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("docker compose is not installed")
	}
	c := &composed{T: t, project: fmt.Sprintf("fk-old-%d", freePort(t)), directory: t.TempDir()}
	policy := "always"
	if strings.Contains(socket, "podman") {
		policy = "no" // an older Podman cannot change it
	}
	text := fmt.Sprintf(oldStack, busybox, c.project, strings.ReplaceAll("httpd -h /data; "+countingApp, "$", "$$"), policy, freePort(t))
	for name, content := range map[string]string{"compose.yaml": text, "app.conf": "hidden-file\n", "films/film": "long"} {
		path := filepath.Join(c.directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { c.docker("compose", "-p", c.project, "down", "--volumes", "--timeout", "2") })
	c.docker("compose", "-p", c.project, "up", "-d")
	return c
}

func (c *composed) docker(arguments ...string) string {
	c.Helper()
	command := exec.Command("docker", arguments...)
	command.Dir, command.Env = c.directory, append(os.Environ(), "DOCKER_HOST="+os.Getenv("FIREKEEPER_TEST_RUNTIME"))
	output, err := command.CombinedOutput()
	if err != nil {
		c.Errorf("docker %v: %v: %s", arguments, err, output)
	}
	return strings.TrimSpace(string(output))
}

func (c *composed) running(name string) bool {
	return c.docker("inspect", "-f", "{{.State.Running}}", name) == "true"
}

// TestHostConvert converts real containers of compose, goes back, fails once, and converts them again.
func TestHostConvert(t *testing.T) {
	old := newComposed(t)
	h := newHost(t)
	h.name = old.project
	h.addTarget()
	database, web := old.project+"-database", old.project+"-web-1"
	h.waitFor("both old containers run", func() bool { return old.docker("exec", web, "cat", "/www/index.html") == "ready" })
	h.adoptProject(old.project)
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	data := old.docker("volume", "inspect", "-f", "{{.Mountpoint}}", old.project+"_data")
	counts := func(after int) int {
		t.Helper()
		h.waitFor("the app continues with its data", func() bool { return h.number(filepath.Join(data, "second")) > after })
		return h.number(filepath.Join(data, "second"))
	}
	before := counts(0)

	plan := h.conversionPlan("")
	t.Logf("%s\n%s", strings.Join(append(plan.GetNotes(), plan.GetWarnings()...), "\n"), plan.GetManifest())
	for _, want := range []string{"existing: " + old.project + "_data", "- database-films", "memory: 64Mi", "stop_timeout: 7s", "database: started", "busybox@sha256:"} {
		if !strings.Contains(plan.GetManifest(), want) {
			t.Errorf("the manifest has no %q", want)
		}
	}
	if strings.Contains(plan.String(), "hidden") || len(plan.GetNewSecrets()) != 2 || !slices.Equal(plan.GetBackedUp(), []string{"data"}) {
		t.Errorf("the plan is %v", plan)
	}

	// The other container finds the database by its new name.
	if !strings.Contains(h.socket, "podman") && (plan.BackupSourceBytes == nil || plan.GetBackupSourceBytes() <= 0) {
		t.Error("missing size for the local docker volume")
	}
	good := strings.Replace(plan.GetManifest(), "http://db/", "http://database/", 1)
	h.startConversion(good, plan.GetRevision())
	h.waitForState(pb.ConversionState_CONVERSION_STATE_SUCCEEDED)
	if old.running(database) || old.running(web) {
		t.Error("an old container still runs")
	}
	before = counts(before)
	for _, instance := range h.instances() {
		environment := old.docker("inspect", "-f", "{{.Config.Env}}", instance.RuntimeID)
		if instance.State != model.ObservedRunning || strings.Contains(environment, "TZ=UTC") != strings.Contains(environment, "DB_PASSWORD=hidden-password") {
			t.Errorf("the new container %+v has %s", instance, environment)
		}
		if strings.Contains(environment, "TZ=UTC") {
			if files := old.docker("exec", instance.RuntimeID, "cat", "/etc/app.conf", "/films/film"); files != "hidden-file\nlong" {
				t.Errorf("the files are %q", files)
			}
		}
	}

	h.waitFor("the old containers can come back", func() bool { return h.stack(h.name).GetConversion().GetCanUndo() })
	if _, err := h.admin.stacks().UndoConversion(t.Context(), connect.NewRequest(&pb.UndoConversionRequest{Change: change(), Stack: h.name, Revision: h.stack(h.name).GetRevision()})); err != nil {
		t.Fatal(err)
	}
	h.waitForState(pb.ConversionState_CONVERSION_STATE_UNDONE)
	h.waitFor("the old containers run", func() bool { return old.running(database) && old.running(web) })
	if left := h.instances(); len(left) > 0 {
		t.Errorf("new containers are left over: %v", left)
	}
	before = counts(before)
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)

	h.startConversion(strings.Replace(good, "mkdir -p /www;", "exit 3; mkdir -p /www;", 1), h.conversionPlan("").GetRevision())
	if conversion := h.waitForState(pb.ConversionState_CONVERSION_STATE_FAILED); !strings.Contains(conversion.GetError(), "web: CRASH_LOOP") {
		t.Errorf("the conversion says %q", conversion.GetError())
	}
	h.waitFor("the old containers run", func() bool { return old.running(database) && old.running(web) })
	before = counts(before)
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)

	h.startConversion(good, h.conversionPlan("").GetRevision())
	h.waitForState(pb.ConversionState_CONVERSION_STATE_SUCCEEDED)
	old.docker("rm", "--volumes", database, web)
	h.waitFor("there is no way back", func() bool { return !h.stack(h.name).GetConversion().GetCanUndo() })
	counts(before)
}

func (h *host) addTarget() {
	h.Helper()
	target := h.directoryFor("target")
	uuid, err := volume.Create(target)
	if err != nil {
		h.Fatal(err)
	}
	if _, err := h.admin.backups().SetBackupTarget(h.Context(), connect.NewRequest(&pb.SetBackupTargetRequest{Change: change(), Target: &pb.BackupTarget{
		Name: "disk", Place: &pb.BackupTarget_Directory{Directory: &pb.DirectoryTarget{Node: "arch", Directory: target, FilesystemUuid: uuid}},
	}})); err != nil {
		h.Fatal(err)
	}
}

// adoptProject takes over only the containers of one compose project.
func (h *host) adoptProject(project string) {
	h.Helper()
	var ids []string
	var version string
	h.waitFor("the containers of "+project, func() bool {
		response, err := h.admin.discovery().List(h.Context(), connect.NewRequest(&pb.DiscoveryServiceListRequest{}))
		if err != nil {
			h.Fatal(err)
		}
		ids = nil
		for _, found := range response.Msg.GetWorkloads() {
			if found.GetComposeProject() == project {
				if found.ProjectVersion == "" {
					h.Fatalf("project unavailable: %s", found.ProjectProblem)
				}
				if len(ids) > 0 && version != found.ProjectVersion {
					h.Fatal("the project has inconsistent versions")
				}
				version = found.ProjectVersion
				ids = append(ids, found.GetId())
			}
		}
		return len(ids) == 2
	})
	draft, err := h.admin.discovery().DraftTakeover(h.Context(), connect.NewRequest(&pb.DraftTakeoverRequest{Ids: ids, Stack: project, TakeoverVersion: version}))
	if err != nil {
		h.Fatal(err)
	}
	plan, err := h.admin.stacks().Plan(h.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: draft.Msg.Manifest, TakeoverVersion: version}))
	if err != nil {
		h.Fatal(err)
	}
	request := &pb.ApplyRequest{Change: change(), Manifest: draft.Msg.Manifest, TakeoverVersion: plan.Msg.TakeoverVersion, Revisions: map[string]uint64{project: plan.Msg.Stacks[0].Revision}}
	if _, err := h.admin.stacks().Apply(h.Context(), connect.NewRequest(request)); err != nil {
		h.Fatal(err)
	}
}

func (h *host) conversionPlan(manifest string) *pb.PlanConversionResponse {
	h.Helper()
	response, err := h.admin.stacks().PlanConversion(h.Context(), connect.NewRequest(&pb.PlanConversionRequest{Stack: h.name, Manifest: manifest}))
	if err != nil || len(response.Msg.GetProblems()) > 0 {
		h.Fatal(response, err)
	}
	return response.Msg
}

func (h *host) startConversion(manifest string, revision uint64) {
	h.Helper()
	_, err := h.admin.stacks().StartConversion(h.Context(), connect.NewRequest(&pb.StartConversionRequest{Change: change(), Stack: h.name, Manifest: manifest, Revision: revision}))
	if err != nil {
		h.Fatal(err)
	}
}

func (h *host) waitForState(want pb.ConversionState) *pb.Conversion {
	h.Helper()
	var conversion *pb.Conversion
	h.waitLonger("the conversion is "+want.String(), func() bool {
		conversion = h.stack(h.name).GetConversion()
		return conversion.GetState() == want || conversion.GetState() == pb.ConversionState_CONVERSION_STATE_FAILED
	})
	if conversion.GetState() != want {
		h.Fatalf("the conversion ended with %v", conversion)
	}
	return conversion
}
