package libvirt

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digitalocean/go-libvirt"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

func TestDaemonThatDoesNotAnswer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "socket")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	driver, ended := New(path), make(chan error, 2)
	go func() { _, err := driver.List(ctx, nil); ended <- err }()
	go func() { ended <- driver.Watch(ctx, func() {}) }()
	for range 2 {
		select {
		case err := <-ended:
			if err == nil {
				t.Error("no error")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the call did not end with its context")
		}
	}
}

func TestRestartProblem(t *testing.T) {
	for policy, safe := range map[string]bool{
		"": true, "<on_crash>destroy</on_crash>": true, "<on_crash>preserve</on_crash>": true,
		"<on_poweroff>destroy</on_poweroff><on_reboot>restart</on_reboot>": true,
		"<on_crash>restart</on_crash>":                                     false,
		"<on_crash>coredump-restart</on_crash>":                            false,
		"<on_poweroff>restart</on_poweroff>":                               false,
	} {
		var defined definition
		if err := xml.Unmarshal([]byte("<domain>"+policy+"</domain>"), &defined); err != nil {
			t.Fatal(err)
		}
		if problem := defined.restartProblem(); (problem == "") != safe {
			t.Errorf("%s: %q", policy, problem)
		}
	}
}

// newDriver returns a driver and a disposable domain that is shut off. The domain in
// FIREKEEPER_TEST_DOMAIN obeys a shutdown request and echoes or serves on port 8080. The tests
// change its definition and restore it.
func newDriver(t *testing.T) (*Driver, string) {
	t.Helper()
	socket, id := os.Getenv("FIREKEEPER_TEST_LIBVIRT"), os.Getenv("FIREKEEPER_TEST_DOMAIN")
	if socket == "" || id == "" {
		t.Skip("FIREKEEPER_TEST_LIBVIRT and FIREKEEPER_TEST_DOMAIN are not set")
	}
	driver := New(socket)
	if state(t, driver, id) != model.ObservedStopped {
		t.Fatal("the test domain must be shut off")
	}
	t.Cleanup(func() { driver.Kill(context.Background(), id) })
	return driver, id
}

func state(t *testing.T, driver *Driver, id string) model.ObservedState {
	t.Helper()
	instances, err := driver.List(t.Context(), []string{id})
	if err != nil || len(instances) != 1 {
		t.Fatalf("%+v, %v", instances, err)
	}
	return instances[0].State
}

func waitFor(t *testing.T, driver *Driver, id string, wanted model.ObservedState) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); state(t, driver, id) != wanted; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the domain is %s, not %s", state(t, driver, id), wanted)
		}
	}
}

func TestLifeOfDomain(t *testing.T) {
	driver, id := newDriver(t)
	events := make(chan struct{}, 100)
	go driver.Watch(t.Context(), func() { events <- struct{}{} })
	time.Sleep(200 * time.Millisecond)

	if err := driver.Stop(t.Context(), id); !errors.Is(err, runtime.ErrRefused) {
		t.Errorf("stop of a stopped domain: %v", err)
	}
	if _, err := driver.Dial(t.Context(), id, 8080); err == nil {
		t.Error("a connection to a stopped domain")
	}
	before := time.Now()
	if err := driver.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if err := driver.Start(t.Context(), id); !errors.Is(err, runtime.ErrRefused) {
		t.Errorf("second start: %v", err)
	}
	instances, err := driver.List(t.Context(), []string{id, "f17e0000-0000-4000-8000-00000000dead"})
	if err != nil || len(instances) != 1 || instances[0].State != model.ObservedRunning {
		t.Fatalf("%+v, %v", instances, err)
	}
	if at := instances[0].StartedAt; at.Before(before.Add(-time.Second)) || at.After(time.Now()) {
		t.Errorf("started at %s, not after %s", at, before)
	}
	connection := dialWhenReady(t, driver, id)
	io.WriteString(connection, "GET / HTTP/1.0\r\n\r\n")
	answer := make([]byte, 5)
	if _, err := io.ReadFull(connection, answer); err != nil || string(answer) != "HTTP/" {
		t.Errorf("read %q, %v", answer, err)
	}
	connection.Close()
	if _, err := driver.Dial(t.Context(), id, 8081); err == nil {
		t.Error("a connection to a closed port")
	}
	if err := driver.Stop(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	for stopped := false; !stopped; {
		stopped = state(t, driver, id) == model.ObservedStopped
		if problem, err := driver.Problem(t.Context(), id, nil); problem != "" || err != nil {
			t.Fatalf("a shutdown looks like a problem: %q, %v", problem, err)
		}
	}
	if len(events) < 2 {
		t.Errorf("%d events", len(events))
	}

	if err := driver.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if err := driver.Kill(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, driver, id, model.ObservedStopped)
}

func dialWhenReady(t *testing.T, driver *Driver, id string) net.Conn {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		connection, err := driver.Dial(t.Context(), id, 8080)
		if err == nil {
			connection.SetDeadline(time.Now().Add(5 * time.Second))
			return connection
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
}

func TestPausedDomain(t *testing.T) {
	driver, id := newDriver(t)
	if err := driver.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if err := driver.change(t.Context(), id, (*libvirt.Libvirt).DomainSuspend); err != nil {
		t.Fatal(err)
	}
	instances, err := driver.List(t.Context(), []string{id})
	if err != nil || instances[0].State != model.ObservedPaused || instances[0].Reason != "libvirt reports paused: a user paused it" {
		t.Errorf("%+v, %v", instances, err)
	}
}

func TestUnsafeDomain(t *testing.T) {
	driver, id := newDriver(t)
	check := func(name, wanted string, volumes ...model.Volume) {
		t.Helper()
		problem, err := driver.Problem(t.Context(), id, volumes)
		if err != nil || (wanted == "") != (problem == "") || !strings.Contains(problem, wanted) {
			t.Errorf("%s: %q, %v", name, problem, err)
		}
	}
	change := func(call func(*libvirt.Libvirt, libvirt.Domain) error) {
		t.Helper()
		if err := driver.change(context.Background(), id, call); err != nil {
			t.Fatal(err)
		}
	}
	var original string
	change(func(client *libvirt.Libvirt, domain libvirt.Domain) (err error) {
		original, err = client.DomainGetXMLDesc(domain, libvirt.DomainXMLInactive)
		return err
	})
	define := func(old, new string) {
		t.Helper()
		if !strings.Contains(original, old) {
			t.Fatalf("the definition has no %s", old)
		}
		change(func(client *libvirt.Libvirt, _ libvirt.Domain) error {
			_, err := client.DomainDefineXML(strings.Replace(original, old, new, 1))
			return err
		})
	}
	defer define("<domain", "<domain")
	autostart := func(value int32) func(*libvirt.Libvirt, libvirt.Domain) error {
		return func(client *libvirt.Libvirt, domain libvirt.Domain) error {
			return client.DomainSetAutostart(domain, value)
		}
	}

	check("safe", "")
	change(autostart(1))
	check("autostart", "autostart is on")
	change(autostart(0))
	define("<on_crash>destroy", "<on_crash>restart")
	check("crash policy", "on_crash is restart")

	var defined definition
	if err := xml.Unmarshal([]byte(original), &defined); err != nil {
		t.Fatal(err)
	}
	image := defined.Disks[0].Source.File
	define(image, image+".missing")
	check("missing disk", "is not readable")

	// /dev/shm is a second filesystem on every Linux host.
	directory, err := os.MkdirTemp("/dev/shm", "firekeeper-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	content, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Chmod(directory, 0o755), os.WriteFile(directory+"/disk", content, 0o644)); err != nil {
		t.Fatal(err)
	}
	define(image, directory+"/disk")
	check("second filesystem", "is not on the root filesystem")
	check("other volume", "is not on the root filesystem", model.Volume{Name: "other", Directory: directory + "-other"})
	check("declared volume", "", model.Volume{Name: "disks", Directory: directory})
	define("<domain", "<domain")

	if err := driver.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	change(func(client *libvirt.Libvirt, domain libvirt.Domain) error { return client.DomainManagedSave(domain, 0) })
	check("managed save", "managed save image")
	change(func(client *libvirt.Libvirt, domain libvirt.Domain) error {
		return client.DomainManagedSaveRemove(domain, 0)
	})
	check("safe again", "")
}
