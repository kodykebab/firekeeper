package tests

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// webSource returns the source of a web server that answers with the text.
func webSource(t *testing.T, text, command string) string {
	t.Helper()
	return packed(t, map[string]string{
		"Dockerfile": "FROM " + busybox + "\nCOPY index.html /www/index.html\nRUN echo built > /www/built\nCMD " + command + "\n",
		"index.html": text,
	})
}

const serveWeb = `["httpd", "-f", "-p", "80", "-h", "/www"]`

// get asks the app through a tunnel, as a device does.
func (h *host) get(ctx context.Context, id string) (string, error) { return h.getAt(ctx, id, 80) }

func (h *host) getAt(ctx context.Context, id string, port uint32) (string, error) {
	ticket, err := h.admin.ticket(ctx, id, port)
	if err != nil {
		return "", err
	}
	connection, err := h.admin.open(ctx, ticket)
	if err != nil {
		return "", err
	}
	defer connection.Close()
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(connection, "GET / HTTP/1.0\r\n\r\n")
	answer, err := io.ReadAll(connection)
	_, body, _ := strings.Cut(string(answer), "\r\n\r\n")
	return body, err
}

func (h *host) wantAnswer(id, want string) {
	h.Helper()
	if got, err := h.get(h.Context(), id); got != want || err != nil {
		h.Errorf("the app answers %q, %v, want %q", got, err, want)
	}
}

// TestHostDeploy builds, pushes, pulls, switches and rolls back on a real runtime.
func TestHostDeploy(t *testing.T) {
	h := newHost(t)
	h.applyWorkloads("", "  web:\n    container: { build: { tests: { image: \""+busybox+"\", run: [\"echo checked > result\", \"grep -q checked result && ! grep -q wrong index.html\"] } }, memory: 32Mi, init: true }\n    health: { http: { port: 80, path: / }, interval: 1s }\n")
	id := h.only().GetId()
	deploy := func(source string) (*pb.DeployResult, pb.JobState) {
		t.Helper()
		start := time.Now()
		result, log, err := h.deploy(t.Context(), h.admin, id, "", source)
		if err != nil {
			t.Fatalf("%v\n%s", err, log)
		}
		built := time.Since(start)
		state := h.finished(result.GetJobIds()[0], 3*time.Minute)
		t.Logf("built in %s, %s after %s", built.Round(time.Millisecond), state, time.Since(start).Round(time.Millisecond))
		return result, state
	}

	first, state := deploy(webSource(t, "one", serveWeb))
	if state != pb.JobState_JOB_STATE_SUCCEEDED {
		t.Fatalf("the first deploy is %s: %v", state, h.only().GetStatus())
	}
	h.wantAnswer(id, "one")

	// The app answers all the time while the next version replaces it.
	var requests, failures atomic.Int64
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if body, err := h.get(t.Context(), id); err != nil || body != "one" && body != "two" {
				failures.Add(1)
				t.Logf("request %d: %q, %v", requests.Load(), body, err)
			}
			requests.Add(1)
			time.Sleep(20 * time.Millisecond)
		}
	}()
	if _, state := deploy(webSource(t, "two", serveWeb)); state != pb.JobState_JOB_STATE_SUCCEEDED {
		t.Errorf("the second deploy is %s", state)
	}
	cancel()
	<-done
	t.Logf("%d requests during the switch, %d failed", requests.Load(), failures.Load())
	if failures.Load() > 0 {
		t.Error("the switch lost requests")
	}
	h.wantAnswer(id, "two")

	if _, log, err := h.deploy(t.Context(), h.admin, id, "", webSource(t, "wrong", serveWeb)); err == nil || !strings.Contains(err.Error(), "failed with exit code 1") {
		t.Errorf("a source that fails its tests: %v\n%s", err, log)
	}
	h.wantAnswer(id, "two")

	if _, state := deploy(webSource(t, "three", `["sh", "-c", "echo cannot start; exit 3"]`)); state != pb.JobState_JOB_STATE_FAILED {
		t.Errorf("the broken deploy is %s", state)
	}
	h.wantAnswer(id, "two")

	back, err := h.admin.deploys().Rollback(t.Context(), connect.NewRequest(&pb.RollbackRequest{Change: change(), Target: target(h.only()), Image: first.GetImage()}))
	if err != nil {
		t.Fatal(err)
	}
	if state := h.finished(back.Msg.GetJobIds()[0], time.Minute); state != pb.JobState_JOB_STATE_SUCCEEDED {
		t.Errorf("the rollback is %s: %v", state, h.only().GetStatus())
	}
	h.wantAnswer(id, "one")

	if _, state := deploy(webSource(t, "four", serveWeb)); state != pb.JobState_JOB_STATE_SUCCEEDED {
		t.Errorf("the deploy after the rollback is %s", state)
	}
	h.wantAnswer(id, "four")

	response, err := http.Get("http://" + h.imageAddress + "/v2/")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Errorf("another user of the host got %d", response.StatusCode)
	}
}

// finished waits until a job ends and returns its state.
func (h *host) finished(id string, limit time.Duration) (state pb.JobState) {
	h.Helper()
	h.waitUntil("the job ends", time.Now().Add(limit), func() bool {
		response, err := h.admin.jobs().Get(h.Context(), connect.NewRequest(&pb.JobServiceGetRequest{Id: id}))
		if err != nil {
			h.Fatal(err)
		}
		state = response.Msg.GetJob().GetState()
		return state != pb.JobState_JOB_STATE_WAITING && state != pb.JobState_JOB_STATE_RUNNING
	})
	return state
}

// TestHostBuildpacks builds an app without a Dockerfile. The builder image has 6 GB.
func TestHostBuildpacks(t *testing.T) {
	h := newHost(t)
	if os.Getenv("FIREKEEPER_TEST_BUILDPACKS") == "" {
		t.Skip("FIREKEEPER_TEST_BUILDPACKS is not set")
	}
	h.applyWorkloads("", "  web:\n    container: { build: { buildpacks: true, env: { BP_GO_BUILD_LDFLAGS: \"-X main.setting=works\" } }, memory: 128Mi, env: { PORT: \"8080\" } }\n    health: { http: { port: 8080, path: / }, interval: 1s }\n")
	id := h.only().GetId()
	_, log, err := h.deploy(t.Context(), h.admin, id, "", packed(t, map[string]string{"notes.txt": "no app"}))
	if err == nil || !strings.Contains(log, "No buildpack knows this app") {
		t.Errorf("a directory without an app: %v, %s", err, log)
	}
	source := packed(t, map[string]string{
		"go.mod":  "module example.com/web\n\ngo 1.24\n",
		"main.go": "package main\n\nimport (\n\t\"fmt\"\n\t\"net/http\"\n\t\"os\"\n)\n\nvar setting = \"is missing\"\n\nfunc main() {\n\thttp.ListenAndServe(\":\"+os.Getenv(\"PORT\"), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, \"user \", os.Getuid(), \" \", setting) }))\n}\n",
	})
	result, log, err := h.deploy(t.Context(), h.admin, id, "", source)
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	if state := h.finished(result.GetJobIds()[0], 3*time.Minute); state != pb.JobState_JOB_STATE_SUCCEEDED {
		t.Fatalf("the deploy is %s: %v", state, h.only().GetStatus())
	}
	if got, err := h.getAt(t.Context(), id, 8080); err != nil || got != "user 1002 works" {
		t.Errorf("the app answers %q, %v", got, err)
	}

	// The agent dies during a build. The next one deletes what is left.
	runtime, err := client.New(client.WithHost(h.socket))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go h.deploy(ctx, h.admin, id, "", source)
	var volumes []string
	h.waitFor("a step of the build", func() bool {
		volumes = buildVolumes(t, runtime)
		return len(volumes) == 2
	})
	h.kill()
	h.start()
	h.waitFor("the end of the build", func() bool { return len(buildVolumes(t, runtime)) == 0 })
	for _, name := range volumes {
		if _, err := runtime.VolumeInspect(t.Context(), name, client.VolumeInspectOptions{}); !errdefs.IsNotFound(err) {
			t.Errorf("the volume %s is left over: %v", name, err)
		}
	}
}

// buildVolumes lists the volumes of the containers of a build.
func buildVolumes(t *testing.T, runtime *client.Client) (names []string) {
	t.Helper()
	list, err := runtime.ContainerList(t.Context(), client.ContainerListOptions{All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list.Items {
		if item.Labels["io.firekeeper.phase"] == "" {
			continue
		}
		details, err := runtime.ContainerInspect(t.Context(), item.ID, client.ContainerInspectOptions{})
		if err != nil {
			continue // it is gone by now
		}
		for _, mounted := range details.Container.Mounts {
			if !slices.Contains(names, mounted.Name) {
				names = append(names, mounted.Name)
			}
		}
	}
	return names
}

func packed(t *testing.T, files map[string]string) string {
	t.Helper()
	var packed bytes.Buffer
	archive := tar.NewWriter(&packed)
	for name, content := range files {
		err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))})
		if _, writeErr := archive.Write([]byte(content)); errors.Join(err, writeErr) != nil {
			t.Fatal(err, writeErr)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return packed.String()
}
