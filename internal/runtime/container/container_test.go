package container

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

const image = "docker.io/library/busybox:1.37"

func TestDigest(t *testing.T) {
	const sum = "@sha256:0123456789012345678901234567890123456789012345678901234567890123"
	got, err := digest("docker.io/library/web:1", []string{"ghcr.io/other/web" + sum, "web" + sum})
	if err != nil || got != "docker.io/library/web"+sum {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := digest("docker.io/library/web:1", nil); err == nil {
		t.Error("an image without a digest was accepted")
	}
}

// newDriver connects to the runtime in FIREKEEPER_TEST_RUNTIME, such as unix:///run/docker.sock.
func newDriver(t *testing.T) *Driver {
	t.Helper()
	socket := os.Getenv("FIREKEEPER_TEST_RUNTIME")
	if socket == "" {
		t.Skip("FIREKEEPER_TEST_RUNTIME is not set")
	}
	driver, err := New(Options{
		Socket: socket, Authority: "test-" + uuid.NewString(), SecretDirectory: filepath.Join(t.TempDir(), "secrets"),
		LANAddress: func() (string, error) { return "", errors.New("no LAN in tests") },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		instances, _ := driver.List(ctx, nil)
		for _, instance := range instances {
			if _, err := driver.client.ContainerRemove(ctx, instance.RuntimeID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); err != nil {
				t.Error(err)
			}
		}
		driver.Close()
	})
	return driver
}

func request(driver *Driver, script string) runtime.CreateRequest {
	return runtime.CreateRequest{
		Authority: driver.authority,
		Intent: model.Intent{
			WorkloadID: "w1", Stack: "fktest-" + driver.authority[5:13], Name: "web", Generation: 3,
			Container: &model.Container{Command: []string{"sh", "-c", script}, MemoryBytes: 32 << 20, CPUs: 0.5},
		},
	}
}

func freePort(t *testing.T) uint16 {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return uint16(listener.Addr().(*net.TCPAddr).Port)
}

func waitFor(t *testing.T, driver *Driver, state model.ObservedState) model.Instance {
	t.Helper()
	var last []model.Instance
	for range 100 {
		instances, err := driver.List(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(instances) == 1 && instances[0].State == state {
			return instances[0]
		}
		last = instances
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("no container became %s: %+v", state, last)
	return model.Instance{}
}

func TestLifecycle(t *testing.T) {
	t.Parallel()
	driver := newDriver(t)
	ctx := t.Context()
	digest, err := driver.Pull(ctx, image)
	if err != nil || !strings.Contains(digest, "@sha256:") {
		t.Fatalf("pull: %q, %v", digest, err)
	}
	volume := t.TempDir()
	if err := os.Chmod(volume, 0o777); err != nil {
		t.Fatal(err)
	}
	wanted := request(driver, `trap 'exit 3' TERM; echo ready; cat /run/key > /data/copy; echo -n "$GREETING" >> /data/copy; echo x > /run/key || echo -n " protected" >> /data/copy; while :; do sleep 0.1; done`)
	wanted.Image = digest
	wanted.Environment = map[string]string{"GREETING": "hello"}
	wanted.Intent.Volumes = []model.Volume{{Name: "data", Directory: volume}}
	wanted.Intent.Container.Mounts = []model.Mount{{Volume: "data", Path: "/data"}, {Secret: "key", Path: "/run/key"}}
	wanted.Intent.Container.Ports = []model.Port{{Container: 80, Host: freePort(t), Protocol: "tcp"}}
	wanted.SecretFiles = map[string][]byte{"/run/key": []byte("secret ")}

	id, err := driver.Create(ctx, wanted)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := driver.Create(ctx, wanted); err == nil {
		t.Error("a second container got the same name")
	}
	created := waitFor(t, driver, model.ObservedCreated)
	if created.RuntimeID != id || created.WorkloadID != "w1" || created.Generation != 3 || created.ImageDigest != digest || !created.StartedAt.IsZero() {
		t.Errorf("created: %+v", created)
	}

	changed := make(chan struct{}, 100)
	go driver.Watch(ctx, func() { changed <- struct{}{} })
	time.Sleep(time.Second)
	if err := driver.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := driver.Start(ctx, id); err != nil {
		t.Errorf("a second start failed: %v", err)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Error("the start caused no event")
	}
	if running := waitFor(t, driver, model.ObservedRunning); running.ProcessID == 0 || time.Since(running.StartedAt) > time.Minute {
		t.Errorf("running: %+v", running)
	}
	time.Sleep(time.Second)
	if content, err := os.ReadFile(filepath.Join(volume, "copy")); err != nil || string(content) != "secret hello protected" {
		t.Errorf("the container wrote %q, %v", content, err)
	}
	if err := driver.Delete(ctx, id); err == nil {
		t.Fatal("a running container was deleted")
	}
	if err := driver.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
	if stopped := waitFor(t, driver, model.ObservedStopped); stopped.ExitCode != 3 {
		t.Errorf("stopped: %+v", stopped)
	}
	if err := driver.Stop(ctx, id); !errors.Is(err, runtime.ErrRefused) {
		t.Errorf("a stop of a stopped container: %v", err)
	}
	var logs strings.Builder
	if err := driver.Logs(ctx, id, false, 100, &logs, &logs); err != nil || !strings.HasPrefix(logs.String(), "ready\n") {
		t.Errorf("logs: %q, %v", logs.String(), err)
	}
	orphan := filepath.Join(driver.secretDirectory, "fk-gone.web-1")
	if err := os.Mkdir(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := driver.CleanSecrets(ctx); err != nil {
		t.Error(err)
	}
	if left, _ := os.ReadDir(driver.secretDirectory); len(left) != 1 || left[0].Name() != runtime.ContainerName(wanted.Intent) {
		t.Errorf("secret files after the cleanup: %v", left)
	}
	if err := driver.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(driver.secretDirectory); len(left) != 0 {
		t.Errorf("the secret files stayed: %v", left)
	}
	if instances, err := driver.List(ctx, nil); err != nil || len(instances) != 0 {
		t.Errorf("left: %v, %v", instances, err)
	}
}

func TestStopNeverForces(t *testing.T) {
	t.Parallel()
	driver := newDriver(t)
	digest, err := driver.Pull(t.Context(), image)
	if err != nil {
		t.Fatal(err)
	}
	wanted := request(driver, `trap '' TERM; while :; do sleep 1; done`)
	wanted.Image = digest
	id, err := driver.Create(t.Context(), wanted)
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if err := driver.Stop(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(12 * time.Second)
	waitFor(t, driver, model.ObservedRunning)
	if err := driver.Kill(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if killed := waitFor(t, driver, model.ObservedStopped); killed.ExitCode != 137 {
		t.Errorf("killed: %+v", killed)
	}
}

func TestMissingVolumeIsRefused(t *testing.T) {
	t.Parallel()
	driver := newDriver(t)
	digest, err := driver.Pull(t.Context(), image)
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	wanted := request(driver, "true")
	wanted.Image = digest
	wanted.Intent.Volumes = []model.Volume{{Name: "data", Directory: missing}}
	wanted.Intent.Container.Mounts = []model.Mount{{Volume: "data", Path: "/data"}}
	id, err := driver.Create(t.Context(), wanted)
	if err == nil {
		err = driver.Start(t.Context(), id)
	}
	if err == nil {
		t.Error("a container started without its volume")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Error("the runtime created the missing directory")
	}
}

// TestImageVolumes uses an image that declares a volume for /data.
func TestImageVolumes(t *testing.T) {
	t.Parallel()
	for name, mounted := range map[string]bool{"covered": true, "not covered": false} {
		t.Run(name, func(t *testing.T) {
			driver := newDriver(t)
			digest, err := driver.Pull(t.Context(), "docker.io/library/redis:7-alpine")
			if err != nil {
				t.Fatal(err)
			}
			wanted := request(driver, "sleep 100")
			wanted.Image = digest
			var want []string
			if mounted {
				wanted.Intent.Volumes = []model.Volume{{Name: "data", Directory: t.TempDir()}}
				wanted.Intent.Container.Mounts = []model.Mount{{Volume: "data", Path: "/data"}}
			} else {
				want = []string{"/data"}
			}
			if _, err := driver.Create(t.Context(), wanted); err != nil {
				t.Fatal(err)
			}
			instances, err := driver.List(t.Context(), nil)
			if err != nil || len(instances) != 1 || !slices.Equal(instances[0].ImageVolumes, want) {
				t.Errorf("%+v, %v", instances, err)
			}
		})
	}
}

func TestFreeze(t *testing.T) {
	driver := newDriver(t)
	wanted := request(driver, "trap 'exit 0' TERM; while :; do sleep 1; done")
	var err error
	if wanted.Image, err = driver.Pull(t.Context(), "docker.io/library/busybox:1.37"); err != nil {
		t.Fatal(err)
	}
	id, err := driver.Create(t.Context(), wanted)
	if err != nil {
		t.Fatal(err)
	}
	state := func() model.Instance {
		instances, err := driver.List(t.Context(), nil)
		if err != nil || len(instances) != 1 {
			t.Fatalf("%+v, %v", instances, err)
		}
		return instances[0]
	}
	if err := driver.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	before := state()
	if err := driver.Freeze(t.Context(), id); err != nil || state().State != model.ObservedPaused {
		t.Fatalf("freeze: %v, %+v", err, state())
	}
	if err := driver.Freeze(t.Context(), id); !errors.Is(err, runtime.ErrRefused) {
		t.Errorf("a second freeze is not certainly without effect: %v", err)
	}
	if err := driver.Thaw(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if after := state(); after.State != model.ObservedRunning || !after.StartedAt.Equal(before.StartedAt) || after.ProcessID != before.ProcessID {
		t.Errorf("the container changed: %+v, %+v", before, after)
	}
}
