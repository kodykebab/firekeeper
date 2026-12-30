package tests

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent/volume"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/runtime/container"
)

const busybox = "docker.io/library/busybox:1.37"

// host is a real agent process on a real container runtime. The variables
// FIREKEEPER_TEST_RUNTIME and FIREKEEPER_TEST_AGENT name the socket and the program.
type host struct {
	*cluster
	directory string
	volumes   string
	name      string // of the stack; the tests share one runtime
	// imageAddress is different for each host, because the tests share one loopback interface.
	imageAddress string
	// socket is the one of the runtime, also when the agent uses another one in front of it.
	socket  string
	runtime *container.Driver
	process *exec.Cmd
}

func newHost(t *testing.T) *host {
	t.Helper()
	socket := runtimeSocket(t)
	t.Parallel()
	return newHostIn(newCluster(t), socket, os.Getenv("FIREKEEPER_TEST_LIBVIRT"))
}

func runtimeSocket(t *testing.T) string {
	t.Helper()
	socket := os.Getenv("FIREKEEPER_TEST_RUNTIME")
	if socket == "" || os.Getenv("FIREKEEPER_TEST_AGENT") == "" {
		t.Skip("FIREKEEPER_TEST_RUNTIME or FIREKEEPER_TEST_AGENT is not set")
	}
	return socket
}

// newHostIn adds a host to the cluster. Its agent uses these two sockets.
func newHostIn(c *cluster, runtimeSocket, libvirtSocket string) *host {
	c.Helper()
	h := &host{cluster: c, socket: os.Getenv("FIREKEEPER_TEST_RUNTIME")}
	h.join("arch", runtimeSocket, libvirtSocket)
	return h
}

// join starts the agent of a new node.
func (h *host) join(node, runtimeSocket, libvirtSocket string) {
	h.Helper()
	h.directory, h.name = filepath.Join(h.TempDir(), "agent"), strings.ToLower(h.Name())
	h.enroll(node, h.directory)
	// The agent is a separate executable. Keep its port until the configuration is on disk.
	registry, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		h.Fatal(err)
	}
	h.Cleanup(func() { registry.Close() })
	h.imageAddress = registry.Addr().String()
	h.volumes = h.directoryFor("volumes")
	configuration := fmt.Appendf(nil, "directory: %s\nruntime: %s\nlibvirt: %q\nlisten: [\"127.0.0.1:0\"]\nimages: %s\nimage_address: %s\nvolumes: %s\n",
		h.directory, runtimeSocket, libvirtSocket, h.TempDir(), h.imageAddress, h.volumes)
	if err := os.WriteFile(h.directory+".yaml", configuration, 0o600); err != nil {
		h.Fatal(err)
	}
	h.process = exec.Command(os.Getenv("FIREKEEPER_TEST_AGENT"), "-config", h.directory+".yaml", "run")
	registry.Close()
	h.start()
	me, err := h.admin.identities().WhoAmI(h.Context(), connect.NewRequest(&pb.WhoAmIRequest{}))
	if err != nil {
		h.Fatal(err)
	}
	h.runtime = h.driver(me.Msg.GetAuthorityId())
	h.Cleanup(h.clean)
	h.waitForNode(node, pb.Connectivity_CONNECTIVITY_ONLINE)
}

// driver controls the containers of one authority without the agent.
func (h *host) driver(authority string) *container.Driver {
	h.Helper()
	driver, err := container.New(container.Options{
		Socket: h.socket, Authority: authority, Registry: runtime.Registry{Address: h.imageAddress},
	})
	if err != nil {
		h.Fatal(err)
	}
	return driver
}

func (h *host) start() {
	h.Helper()
	h.process = exec.Command(h.process.Path, h.process.Args[1:]...)
	if testing.Verbose() {
		h.process.Stderr = os.Stderr
	}
	if err := h.process.Start(); err != nil {
		h.Fatal(err)
	}
}

func (h *host) kill() {
	h.process.Process.Kill()
	h.process.Wait()
}

func (h *host) clean() {
	h.kill()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := errors.Join(h.runtime.RemoveHelpers(ctx), h.runtime.RemoveCopies(ctx), h.runtime.KeepLinks(ctx, nil)); err != nil {
		h.Error(err)
	}
	for _, instance := range h.instances() {
		if instance.State == model.ObservedPaused {
			h.runtime.Thaw(ctx, instance.RuntimeID)
		}
		if instance.State == model.ObservedRunning || instance.State == model.ObservedPaused {
			h.runtime.Kill(ctx, instance.RuntimeID)
		}
	}
	for range 50 {
		left := h.instances()
		if len(left) == 0 {
			if os.Getuid() != 0 {
				// The files of a rootless container belong to users that only Podman can remove. TempDir reports what stays.
				exec.CommandContext(ctx, "podman", "unshare", "rm", "-rf", h.volumes).Run()
			}
			return
		}
		for _, instance := range left {
			h.runtime.Delete(ctx, instance.RuntimeID)
		}
		time.Sleep(100 * time.Millisecond)
	}
	h.Error("containers are left over")
}

func (h *host) instances() []model.Instance {
	h.Helper()
	instances, err := h.runtime.List(context.Background(), nil)
	if err != nil {
		h.Fatal(err)
	}
	return instances
}

// applyWorkloads applies the stack of this test with the indented YAML of its workloads.
func (h *host) applyWorkloads(volumes, workloads string) {
	h.Helper()
	text := "apiVersion: firekeeper/v1\nkind: Stack\nname: " + h.name + "\nnode: arch\n" + volumes + "workloads:\n" + workloads
	if _, err := h.apply(h.admin, text); err != nil {
		h.Fatal(err)
	}
}

// volume returns the YAML of a new volume "data" and its directory.
func (h *host) volume() (yaml, directory string) {
	h.Helper()
	directory = h.TempDir()
	if err := os.Chmod(directory, 0o777); err != nil {
		h.Fatal(err)
	}
	uuid, err := volume.Create(directory)
	if err != nil {
		h.Fatal(err)
	}
	return fmt.Sprintf("volumes:\n  data: { directory: %s, filesystem: %s }\n", directory, uuid), directory
}

func shell(name, script, more string) string {
	return fmt.Sprintf("  %s:\n    container: { image: %s, memory: 32Mi, command: [sh, -c, %q]%s }\n", name, busybox, script, more)
}

func (h *host) only() *pb.Workload { return h.stack(h.name).GetWorkloads()[0] }

func TestHostAgentCrash(t *testing.T) {
	h := newHost(t)
	const script = "trap 'exit 0' TERM; while :; do sleep 0.1; done"
	volumes, _ := h.volume()
	h.applyWorkloads(volumes, shell("db", script, ", mounts: [{ volume: data, path: /data }]")+shell("web", script, ""))
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	db, web := h.stack(h.name).GetWorkloads()[0].GetId(), h.stack(h.name).GetWorkloads()[1].GetId()
	most := make(chan map[string]int)
	watching, stopWatching := context.WithCancel(t.Context())
	go func() {
		highest := map[string]int{}
		for watching.Err() == nil {
			running := map[string]int{}
			instances, _ := h.runtime.List(watching, nil)
			for _, instance := range instances {
				if instance.State == model.ObservedRunning {
					running[instance.WorkloadID]++
					running[fmt.Sprint(instance.WorkloadID, instance.Generation)]++
				}
			}
			for key, count := range running {
				highest[key] = max(highest[key], count)
			}
			time.Sleep(20 * time.Millisecond)
		}
		most <- highest
	}()
	for range 15 {
		if _, err := h.admin.workloads().Restart(t.Context(), connect.NewRequest(&pb.RestartRequest{Change: change(), Targets: []*pb.Target{target(h.stack(h.name).GetWorkloads()[0]), target(h.stack(h.name).GetWorkloads()[1])}})); err != nil {
			t.Fatal(err)
		}
		time.Sleep(rand.N(1200 * time.Millisecond))
		h.kill()
		h.start()
	}
	h.waitFor("the last generation runs alone", func() bool {
		for _, workload := range h.stack(h.name).GetWorkloads() {
			if workload.GetSummary() != pb.Summary_SUMMARY_RUNNING || workload.GetGeneration() != 16 {
				return false
			}
		}
		instances := h.instances()
		return len(instances) == 2 && instances[0].Generation == 16 && instances[1].Generation == 16
	})
	stopWatching()
	for key, count := range <-most {
		// The old and the new version of a workload with no volume run together during the switch.
		if allowed := map[string]int{web: 2}[key]; count > max(allowed, 1) {
			t.Errorf("%d containers of %s ran at the same time (db is %s, web is %s)", count, key, db, web)
		}
	}
}

func TestHostStopTimeout(t *testing.T) {
	h := newHost(t)
	h.applyWorkloads("", shell("web", "trap '' TERM; while :; do sleep 1; done", "")+"    stop_timeout: 3s\n")
	h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	time.Sleep(time.Second)
	before := h.instances()[0]
	if _, err := h.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(h.only())}})); err != nil {
		t.Fatal(err)
	}
	h.waitForSummary(h.name, pb.Summary_SUMMARY_BLOCKED)
	if reason := h.only().GetStatus().GetReason(); reason != "STOP_TIMEOUT" {
		t.Errorf("reason %s", reason)
	}
	time.Sleep(12 * time.Second)
	if after := h.instances()[0]; after.State != model.ObservedRunning || after.ProcessID != before.ProcessID {
		t.Fatalf("the container changed: %+v", after)
	}
	if _, err := h.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(h.only())}, Force: true})); err != nil {
		t.Fatal(err)
	}
	h.waitForSummary(h.name, pb.Summary_SUMMARY_STOPPED)
	if after := h.instances()[0]; after.ExitCode != 137 {
		t.Errorf("the exit code is %d", after.ExitCode)
	}
}

func TestHostCrashLoop(t *testing.T) {
	h := newHost(t)
	volumes, directory := h.volume()
	h.applyWorkloads(volumes, shell("web", "echo x >> /data/starts; exit 1", ", mounts: [{ volume: data, path: /data }]"))
	starts := func() int {
		content, _ := os.ReadFile(filepath.Join(directory, "starts"))
		return strings.Count(string(content), "x")
	}
	h.waitFor("two starts", func() bool { return starts() >= 2 })
	h.kill()
	h.start()
	h.waitForSummary(h.name, pb.Summary_SUMMARY_BLOCKED)
	h.kill()
	h.start()
	time.Sleep(5 * time.Second)
	if reason := h.only().GetStatus().GetReason(); reason != "CRASH_LOOP" || starts() != 5 {
		t.Errorf("reason %s after %d starts", reason, starts())
	}
}

// TestHostBoot is a boot without a reboot: every container is dead, the
// controller is off, and the agent starts.
func TestHostBoot(t *testing.T) {
	h := newHost(t)
	h.applyWorkloads("", shell("db", "sleep 2; httpd -f -p 80 -h /etc", "")+"    health: { tcp: 80 }\n"+
		shell("web", "sleep 1000", ", init: true")+"    depends_on: { db: healthy }\n")
	running := func() bool {
		count := 0
		for _, instance := range h.instances() {
			if instance.State == model.ObservedRunning {
				count++
			}
		}
		return count == 2
	}
	h.waitFor("both run", running)
	h.stop()
	h.kill()
	for _, instance := range h.instances() {
		if err := h.runtime.Kill(t.Context(), instance.RuntimeID); err != nil {
			t.Fatal(err)
		}
	}
	h.waitFor("both are dead", func() bool {
		for _, instance := range h.instances() {
			if instance.State != model.ObservedStopped {
				return false
			}
		}
		return true
	})
	h.start()
	h.waitFor("both run again without a controller", running)
	h.startController()
	db, web := h.stack(h.name).GetWorkloads()[0].GetId(), h.stack(h.name).GetWorkloads()[1].GetId()
	started := map[string]time.Time{}
	for _, instance := range h.instances() {
		started[instance.WorkloadID] = instance.StartedAt
	}
	if gap := started[web].Sub(started[db]); gap < 2*time.Second {
		t.Errorf("web started %s after db, before db was healthy", gap)
	}
}

// TestHostUnhealthy uses a real container.
func TestHostUnhealthy(t *testing.T) {
	h := newHost(t)
	h.applyWorkloads("", shell("web", "mkdir /www; echo ok > /www/ready; httpd -p 80 -h /www; sleep 6; rm /www/ready; sleep 1000", ", init: true")+
		"    health: { http: { port: 80, path: /ready }, interval: 1s, timeout: 1s, failures: 2 }\n    on_unhealthy: restart\n")
	h.waitFor("the container is healthy", func() bool { return h.only().GetStatus().GetHealth() == pb.Health_HEALTH_HEALTHY })
	first := h.instances()[0]
	h.waitFor("the same container starts again", func() bool {
		now := h.instances()[0]
		return now.RuntimeID == first.RuntimeID && now.StartedAt.After(first.StartedAt) && now.State == model.ObservedRunning
	})
}

// TestHostFreeze checks that an idle container sleeps and answers the first connection.
func TestHostFreeze(t *testing.T) {
	h := newHost(t)
	h.applyWorkloads("", shell("web", "mkdir /www; echo awake > /www/index.html; httpd -p 80 -h /www; sleep 1000", ", init: true")+
		"    health: { http: { port: 80, path: / }, interval: 1s }\n    idle: { freeze_after: 10s }\n")
	h.waitLonger("the container sleeps", func() bool { return h.only().GetSummary() == pb.Summary_SUMMARY_ASLEEP })
	before := h.instances()[0]
	for round := range 3 {
		ticket, err := h.admin.ticket(t.Context(), h.only().GetId(), 80)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		connection, err := h.admin.open(t.Context(), ticket)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(connection, "GET / HTTP/1.0\r\n\r\n")
		answer, err := io.ReadAll(connection)
		connection.Close()
		if err != nil || !strings.HasSuffix(string(answer), "awake\n") {
			t.Fatalf("%q, %v", answer, err)
		}
		t.Logf("round %d: the first answer after a sleep took %s", round, time.Since(start).Round(time.Millisecond))
		h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
		h.waitFor("the container sleeps again", func() bool { return h.only().GetSummary() == pb.Summary_SUMMARY_ASLEEP })
	}
	if after := h.instances()[0]; after.RuntimeID != before.RuntimeID || after.ProcessID != before.ProcessID {
		t.Errorf("the container was replaced: %+v, %+v", before, after)
	}
	if _, err := h.admin.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: []*pb.Target{target(h.only())}})); err != nil {
		t.Fatal(err)
	}
	h.waitForSummary(h.name, pb.Summary_SUMMARY_STOPPED)
}

// TestHostStopAfter checks that a long sleep stops the container and that a connection starts the same one.
func TestHostStopAfter(t *testing.T) {
	h := newHost(t)
	h.applyWorkloads("", shell("web", "mkdir -p /www; echo awake > /www/index.html; httpd -p 80 -h /www; sleep 1000", ", init: true")+
		"    health: { http: { port: 80, path: / }, interval: 1s }\n    idle: { freeze_after: 10s, stop_after: 10s }\n")
	before := model.Instance{}
	for round := range 3 {
		h.waitLonger("the container stops", func() bool { return h.only().GetStatus().GetState() == pb.ObservedState_OBSERVED_STATE_STOPPED })
		h.waitForSummary(h.name, pb.Summary_SUMMARY_ASLEEP)
		stopped := h.instances()[0]
		if stopped.ExitCode == 137 {
			t.Error("the container was killed")
		}
		if round > 0 && stopped.RuntimeID != before.RuntimeID {
			t.Errorf("the container was replaced: %+v, %+v", before, stopped)
		}
		before = stopped
		ticket, err := h.admin.ticket(t.Context(), h.only().GetId(), 80)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		connection, err := h.admin.open(t.Context(), ticket)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(connection, "GET / HTTP/1.0\r\n\r\n")
		answer, err := io.ReadAll(connection)
		connection.Close()
		if err != nil || !strings.HasSuffix(string(answer), "awake\n") {
			t.Fatalf("%q, %v", answer, err)
		}
		t.Logf("round %d: the first answer after a stop took %s", round, time.Since(start).Round(time.Millisecond))
		h.waitForSummary(h.name, pb.Summary_SUMMARY_RUNNING)
	}
	if text := h.eventText("workload.crashed"); text != "" {
		t.Errorf("the sleep looks like a crash: %s", text)
	}
	h.waitLonger("the controller knows the sleep", func() bool { return h.idle(h.admin)[0].GetAsleep().AsDuration() > 0 })
	idle := h.idle(h.admin)[0]
	if t.Logf("asleep %s, awake %s, wakes %d, p50 %s, p95 %s", idle.GetAsleep().AsDuration(), idle.GetAwake().AsDuration(), idle.GetWakes(),
		idle.GetWakeP50().AsDuration(), idle.GetWakeP95().AsDuration()); idle.GetWakes() != 3 {
		t.Error("each sleep has one wake")
	}
}

// TestHostExample runs a stack with most keys of the manifest.
func TestHostExample(t *testing.T) {
	h := newHost(t)
	if _, err := h.admin.secrets().Set(t.Context(), connect.NewRequest(&pb.SetRequest{Change: change(), Name: "notes-db-password", Value: []byte("test-only")})); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	volumes, directory := h.volume()
	// The database gets a subdirectory, because it changes the owner of its directory.
	h.applyWorkloads(volumes, `  db:
    container:
      image: docker.io/library/postgres:17-alpine
      memory: 256Mi
      env: { POSTGRES_PASSWORD: { secret: notes-db-password }, PGDATA: /var/lib/postgresql/data/db }
      mounts: [{ volume: data, path: /var/lib/postgresql/data }]
    health: { tcp: 5432 }
`+fmt.Sprintf(`  web:
    container:
      image: docker.io/library/nginx:1.29-alpine
      memory: 64Mi
      cpus: 1.0
      ports: [{ container: 80, host: %d, bind: loopback }]
    health: { http: { port: 80, path: / } }
    on_unhealthy: restart
    depends_on: { db: healthy }
`, port))
	h.waitLonger("the stack is healthy", func() bool {
		for _, workload := range h.stack(h.name).GetWorkloads() {
			if workload.GetSummary() != pb.Summary_SUMMARY_RUNNING || workload.GetStatus().GetHealth() != pb.Health_HEALTH_HEALTHY {
				return false
			}
		}
		return true
	})
	connection, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Errorf("the published port: %v", err)
	} else {
		connection.Close()
	}
	stack := h.stack(h.name)
	if _, err := h.admin.stacks().Remove(t.Context(), connect.NewRequest(&pb.RemoveRequest{Change: change(), Stack: h.name, Revision: stack.GetRevision()})); err != nil {
		t.Fatal(err)
	}
	h.waitFor("all containers are gone", func() bool { return len(h.instances()) == 0 })
	if left, err := os.ReadDir(directory); err != nil || len(left) == 0 {
		t.Errorf("the volume data is gone: %v", err)
	}
	h.emptyVolume(directory)
}

// emptyVolume deletes the files of a container user through a container.
func (h *host) emptyVolume(directory string) {
	h.Helper()
	uuid, err := volume.Create(directory)
	if err != nil {
		h.Fatal(err)
	}
	h.applyWorkloads(fmt.Sprintf("volumes:\n  data: { directory: %s, filesystem: %s }\n", directory, uuid),
		shell("empty", "rm -rf /data/*; sleep 1000", ", init: true, mounts: [{ volume: data, path: /data }]"))
	h.waitFor("the volume is empty", func() bool {
		left, err := os.ReadDir(directory)
		return err == nil && len(left) == 0
	})
}

// TestHostTask runs a task with a dependency, fails a run and stops one that takes too long.
func TestHostTask(t *testing.T) {
	h := newHost(t)
	h.applyWorkloads("", shell("db", "sleep 1000", ", init: true")+
		shell("job", "test -e /tmp/seen && exit 9; touch /tmp/seen", "")+
		"    depends_on: { db: started }\n    task: {}\n"+
		shell("slow", "sleep 1000", ", init: true")+"    task: { timeout: 2s }\n")
	task := func(name string) *pb.Workload {
		for _, workload := range h.stack(h.name).GetWorkloads() {
			if workload.GetName() == name {
				return workload
			}
		}
		return nil
	}
	run := func(name, problem string) {
		t.Helper()
		before := task(name).GetStatus().GetTask().GetLast().GetFinishedAt()
		if _, err := h.admin.workloads().Run(t.Context(), connect.NewRequest(&pb.RunRequest{
			Change: change(), Target: &pb.Target{WorkloadId: task(name).GetId(), ExpectedGeneration: task(name).GetGeneration()},
		})); err != nil {
			t.Fatal(err)
		}
		h.waitFor("the end of "+name, func() bool {
			last := task(name).GetStatus().GetTask().GetLast()
			return last != nil && last.GetFinishedAt().AsTime() != before.AsTime()
		})
		if last := task(name).GetStatus().GetTask().GetLast(); last.GetProblem() != problem {
			t.Errorf("%s: want the problem %q in %v", name, problem, last)
		}
	}
	h.waitFor("two tasks that wait", func() bool {
		return task("job").GetSummary() == pb.Summary_SUMMARY_READY && task("slow").GetSummary() == pb.Summary_SUMMARY_READY
	})
	run("job", "")
	run("job", "") // a new container has no file of the last run
	run("slow", "it ran longer than 2s")
}
