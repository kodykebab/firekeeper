package container

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/backup"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// inContainer runs a script as root in a container with the volume, as an app would.
func inContainer(t *testing.T, driver *Driver, digest, volume, script string) string {
	t.Helper()
	wanted := request(driver, script)
	wanted.Image, wanted.Intent.Volumes = digest, []model.Volume{{Name: "data", Directory: volume}}
	wanted.Intent.Container.Mounts = []model.Mount{{Volume: "data", Path: "/data"}}
	id, err := driver.Create(t.Context(), wanted)
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, driver, model.ObservedStopped)
	var output strings.Builder
	if err := errors.Join(driver.Logs(t.Context(), id, false, 100, &output, &output), driver.Delete(t.Context(), id)); err != nil {
		t.Fatal(err)
	}
	return output.String()
}

func TestHelper(t *testing.T) {
	t.Parallel()
	driver := newDriver(t)
	digest, err := driver.Pull(t.Context(), image)
	if err != nil {
		t.Fatal(err)
	}
	volume, target, socket := t.TempDir(), t.TempDir(), t.TempDir()
	const list = `cd /data && ls -ln private script && cat private`
	before := inContainer(t, driver, digest, volume,
		`cd /data && echo secret > private && chmod 600 private && chown 999:998 private && echo x > script && chmod 4755 script; `+list)
	agent := backup.Agent{
		Freeze: func(context.Context) error { return nil }, Thaw: func(context.Context) error { return nil },
		Snapshot: func() (io.ReadCloser, error) { return nil, nil },
		Blobs:    backup.Store{Directory: target, Path: "notes", Problem: func() string { return "" }},
	}
	do := func(ctx context.Context, readOnly bool, job backup.Job) error {
		job.Repository = model.BackupRepository{Path: "notes", Password: "a key"}
		_, err := backup.Do(ctx, socket, job, agent, func(ctx context.Context) error {
			return driver.RunHelper(ctx, runtime.HelperRequest{Name: runtime.HelperWorker, Command: backup.Command, MemoryBytes: backup.MemoryBytes, Directories: []runtime.HelperDirectory{
				{Source: socket, Path: backup.SocketDirectory},
				{Source: volume, Path: filepath.Join(backup.VolumeDirectory, "data"), ReadOnly: readOnly},
			}})
		})
		return err
	}
	create := backup.Job{Create: &backup.CreateJob{ID: "one", Volumes: []string{"data"}, Keep: model.Keep{Daily: 1}}}
	if err := do(t.Context(), true, create); err != nil {
		t.Fatal(err)
	}
	inContainer(t, driver, digest, volume, `rm /data/private; echo changed > /data/script`)
	for _, job := range []backup.Job{
		{Restore: &backup.RestoreJob{BackupID: "one", ID: "r1", Volumes: []string{"data"}}},
		{Swap: &backup.SwapJob{ID: "r1", Volumes: []string{"data"}}},
	} {
		if err := do(t.Context(), false, job); err != nil {
			t.Fatal(err)
		}
	}
	if after := inContainer(t, driver, digest, volume, list); after != before {
		t.Errorf("before:\n%safter:\n%s", before, after)
	}

	t.Run("the helper ends with the context", func(t *testing.T) {
		agent.Freeze = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		create.Create.ID = "two"
		if err := do(ctx, true, create); err == nil {
			t.Error("the job succeeded")
		}
		list, err := driver.client.ContainerList(t.Context(), client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", labelHelper+"="+driver.authority)})
		if err != nil || len(list.Items) > 0 {
			t.Errorf("%d helpers are left, %v", len(list.Items), err)
		}
	})
	inContainer(t, driver, digest, volume, `rm -rf /data/* /data/.[a-z]*`)
	if entries, _ := os.ReadDir(volume); len(entries) > 0 {
		t.Error("the volume is not empty at the end")
	}
}

// TestRemoveHelper covers an agent that died while its helper ran.
func TestRemoveHelper(t *testing.T) {
	t.Parallel()
	driver := newDriver(t)
	if _, err := driver.Pull(t.Context(), image); err != nil {
		t.Fatal(err)
	}
	created, err := driver.createHelper(t.Context(), driver.helperName(runtime.HelperWorker), client.ContainerCreateOptions{
		Name: driver.helperName(runtime.HelperWorker), Config: &container.Config{Image: image, Entrypoint: []string{"sleep", "9999"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := driver.client.ContainerStart(t.Context(), created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatal(err)
	}
	// The second call finds nothing.
	for range 2 {
		if err := driver.RemoveHelpers(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := driver.client.ContainerInspect(t.Context(), created.ID, client.ContainerInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Errorf("the helper is left over: %v", err)
	}
}

// TestLateCopy covers an agent that died while the runtime still created a copy, so that the cleanup did not see it.
func TestLateCopy(t *testing.T) {
	t.Parallel()
	driver := newDriver(t)
	digest, err := driver.Pull(t.Context(), image)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := driver.RemoveCopies(context.Background()); err != nil {
			t.Error(err)
		}
	})
	wanted := request(driver, "sleep 9999")
	wanted.Image = digest
	late, err := driver.StartCopy(t.Context(), wanted)
	if err != nil {
		t.Fatal(err)
	}
	id, err := driver.StartCopy(t.Context(), wanted)
	if err != nil || id == late {
		t.Fatalf("the second copy: %q, %v", id, err)
	}
	if copied, err := driver.Copy(t.Context(), id); err != nil || copied.State != model.ObservedRunning {
		t.Errorf("the second copy: %+v, %v", copied, err)
	}
}
