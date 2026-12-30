package container

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/transport"
)

func sourceArchive(t *testing.T) *bytes.Reader {
	t.Helper()
	var content bytes.Buffer
	archive := tar.NewWriter(&content)
	err := archive.WriteHeader(&tar.Header{Name: "app/main.txt", Mode: 0o644, Size: 5})
	_, writeErr := archive.Write([]byte("hello"))
	if err := errors.Join(err, writeErr, archive.Close()); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(content.Bytes())
}

// testLeftovers names the containers, the anonymous volumes and the network of the tests that still exist.
func testLeftovers(t *testing.T, driver *Driver) (names []string) {
	t.Helper()
	list, err := driver.client.ContainerList(t.Context(), client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", labelPhase+"="+driver.authority)})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list.Items {
		names = append(names, item.ID)
		for _, mounted := range item.Mounts {
			names = append(names, mounted.Name)
		}
	}
	networks, err := driver.ownNetworks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return append(names, networks...)
}

func TestTests(t *testing.T) {
	t.Parallel()
	driver := newDriver(t)
	address, err := transport.LANAddress()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(address, "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	run := func(ctx context.Context, commands ...string) (string, error) {
		t.Helper()
		var log strings.Builder
		err := driver.Test(ctx, runtime.TestRequest{
			Image: image, Commands: commands, Environment: map[string]string{"CI": "true"}, Archive: sourceArchive(t), MemoryBytes: 64 << 20, Log: &log,
		})
		if left := testLeftovers(t, driver); len(left) > 0 {
			t.Errorf("%q left %q", commands, left)
		}
		return log.String(), err
	}

	log, err := run(t.Context(), "cat app/main.txt; echo; pwd; id -u; echo $CI; echo kept > /tmp/file; echo kept > app/file", "cat /tmp/file app/file >&2")
	if err != nil || !strings.Contains(log, "hello\n/workspace\n0\ntrue\n$ cat /tmp/file app/file >&2\nkept\nkept\n") {
		t.Errorf("good tests: %v, %q", err, log)
	}
	log, err = run(t.Context(), "false; echo after", "echo never")
	if err == nil || err.Error() != `the test "false; echo after" failed with exit code 1` || strings.Contains(log, "\nafter\n") || strings.Contains(log, "never") {
		t.Errorf("a failed test: %v, %q", err, log)
	}
	if _, err := run(t.Context(), "nc -w 3 -z "+address+" "+port); err == nil || !strings.Contains(err.Error(), "failed with exit code 1") {
		t.Errorf("the tests reach a private address: %v", err)
	}
	if _, err := run(t.Context(), "dd if=/dev/zero of=/dev/null bs=200M count=1"); err == nil {
		t.Error("the tests use more memory than their limit")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := run(ctx, "sleep 60"); err == nil || time.Since(start) > 20*time.Second {
		t.Errorf("tests without an end: %v after %s", err, time.Since(start))
	}
}

// TestCleanTests covers an agent that died while the tests ran.
func TestCleanTests(t *testing.T) {
	t.Parallel()
	driver := newDriver(t)
	if _, err := driver.Pull(t.Context(), image); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.startTests(t.Context(), image, runtime.TestRequest{Archive: sourceArchive(t), MemoryBytes: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	before := testLeftovers(t, driver)
	if len(before) != 3 || !slices.Contains(before, driver.testNetwork()) {
		t.Fatalf("the tests have %q", before)
	}
	for range 2 { // the second call finds nothing
		if err := driver.CleanBuilds(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if left := testLeftovers(t, driver); len(left) > 0 {
		t.Errorf("left: %q", left)
	}
	if _, err := driver.client.VolumeInspect(t.Context(), before[1], client.VolumeInspectOptions{}); err == nil {
		t.Errorf("the volume %s is left", before[1])
	}
}
