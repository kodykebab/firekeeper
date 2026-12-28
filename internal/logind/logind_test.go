package logind

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// recorder sends the name of each call.
type recorder struct {
	calls chan string
	hangs bool
}

func (r recorder) Sleep(ctx context.Context) {
	r.calls <- "sleep"
	if r.hangs {
		<-ctx.Done()
	}
}
func (r recorder) Wake()                    { r.calls <- "wake" }
func (r recorder) Shutdown(context.Context) { r.calls <- "shutdown" }

func (r recorder) want(t *testing.T, name string) {
	t.Helper()
	select {
	case got := <-r.calls:
		if got != name {
			t.Errorf("got %s, want %s", got, name)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no %s", name)
	}
}

// fakeLogind gives out the write end of a pipe. A read returns when the agent closes its copy.
type fakeLogind struct{ inhibitors chan *os.File }

func (f fakeLogind) Inhibit(what, _, _, mode string) (dbus.UnixFD, *dbus.Error) {
	if (what != "sleep" && what != "shutdown") || mode != "delay" { // as polkit does for an unprivileged user
		return 0, dbus.MakeFailedError(os.ErrInvalid)
	}
	read, write, err := os.Pipe()
	if err != nil {
		return 0, dbus.MakeFailedError(err)
	}
	f.inhibitors <- read
	descriptor := dbus.UnixFD(write.Fd())
	time.AfterFunc(time.Second/2, func() { write.Close() }) // the reply carries a duplicate
	return descriptor, nil
}

// privateBus starts a bus for this test. It needs the program dbus-daemon.
func privateBus(t *testing.T) string {
	t.Helper()
	program, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon is not installed")
	}
	address := "unix:path=" + filepath.Join(t.TempDir(), "bus")
	command := exec.Command(program, "--session", "--nofork", "--print-address", "--address="+address)
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { command.Process.Kill(); command.Wait() })
	buffer := make([]byte, 500)
	count, err := output.Read(buffer)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(buffer[:count]))
}

func connection(t *testing.T, address string) *dbus.Conn {
	t.Helper()
	connection, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close() })
	return connection
}

func wantReleased(t *testing.T, inhibitors []*os.File) {
	t.Helper()
	for _, inhibitor := range inhibitors {
		inhibitor.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := inhibitor.Read(make([]byte, 1)); err != io.EOF {
			t.Fatalf("the inhibitor stayed: %v", err)
		}
	}
}

func TestSleepAndShutdown(t *testing.T) {
	address := privateBus(t)
	server := connection(t, address)
	fake := fakeLogind{make(chan *os.File, 10)}
	if err := server.Export(fake, path, manager); err != nil {
		t.Fatal(err)
	}
	if _, err := server.RequestName(service, 0); err != nil {
		t.Fatal(err)
	}
	calls := recorder{make(chan string, 10), true}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go Watch(ctx, func() (*dbus.Conn, error) { return dbus.Connect(address) }, calls, slog.New(slog.DiscardHandler))

	first := []*os.File{<-fake.inhibitors, <-fake.inhibitors}
	emit := func(member string, starts bool) {
		if err := server.Emit(path, manager+"."+member, starts); err != nil {
			t.Fatal(err)
		}
	}
	started := time.Now()
	emit("PrepareForSleep", true)
	calls.want(t, "sleep")
	wantReleased(t, first)
	if held := time.Since(started); held > 1500*time.Millisecond {
		t.Errorf("a handler that hangs delayed the sleep by %s", held)
	}
	emit("PrepareForSleep", false)
	calls.want(t, "wake")
	second := []*os.File{<-fake.inhibitors, <-fake.inhibitors} // the next sleep is delayed again
	emit("PrepareForShutdown", true)
	calls.want(t, "shutdown")
	wantReleased(t, second)
}

// TestRealLogind only takes and releases the inhibitor. It never makes the host sleep.
func TestRealLogind(t *testing.T) {
	if os.Getenv("FIREKEEPER_TEST_LOGIND") == "" {
		t.Skip("FIREKEEPER_TEST_LOGIND is not set")
	}
	connection, err := dbus.ConnectSystemBus()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	listed := func() bool {
		output, err := exec.Command("systemd-inhibit", "--list").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(output), "Firekeeper agent")
	}
	held, err := inhibit(t.Context(), connection)
	if err != nil {
		t.Fatal(err)
	}
	if !listed() {
		t.Error("logind does not list the inhibitor")
	}
	held.release()
	time.Sleep(200 * time.Millisecond)
	if listed() {
		t.Error("the inhibitor stayed after its release")
	}
}

// TestLostBus checks that a sleep without a reported end does not stop the changes for good.
func TestLostBus(t *testing.T) {
	address := privateBus(t)
	server := connection(t, address)
	fake := fakeLogind{make(chan *os.File, 10)}
	if err := server.Export(fake, path, manager); err != nil {
		t.Fatal(err)
	}
	if _, err := server.RequestName(service, 0); err != nil {
		t.Fatal(err)
	}
	calls := recorder{make(chan string, 10), false}
	client := connection(t, address)
	go Watch(t.Context(), func() (*dbus.Conn, error) { return client, nil }, calls, slog.New(slog.DiscardHandler))
	<-fake.inhibitors
	<-fake.inhibitors
	if err := server.Emit(path, manager+".PrepareForSleep", true); err != nil {
		t.Fatal(err)
	}
	calls.want(t, "sleep")
	client.Close()
	calls.want(t, "wake")
}

// sessionClass answers for one session of logind.
type sessionClass string

func (c sessionClass) Get(string, string) (dbus.Variant, *dbus.Error) {
	return dbus.MakeVariant(string(c)), nil
}

// suspendingLogind also lists sessions and inhibitors, and counts the requests to suspend.
type suspendingLogind struct {
	fakeLogind
	suspended chan bool
	refusal   *dbus.Error
}

func (suspendingLogind) ListSessions() ([]session, *dbus.Error) {
	return []session{{ID: "1", User: "ada", Path: path + "/session/_1"}, {ID: "2", User: "firekeeper", Path: path + "/session/_2"}, {ID: "3", User: "ada", Path: path + "/session/_1"}}, nil
}

func (suspendingLogind) ListInhibitors() ([]inhibitor, *dbus.Error) {
	return []inhibitor{
		{What: "shutdown:sleep", Who: "Firekeeper agent", Why: "announce", Mode: "delay"},
		{What: "handle-lid-switch", Who: "desktop", Why: "a screen", Mode: "block"},
		{What: "shutdown:sleep", Who: "apt", Why: "an installation", Mode: "block"},
	}, nil
}

func (l suspendingLogind) Suspend(interactive bool) *dbus.Error {
	if l.refusal != nil {
		return l.refusal
	}
	l.suspended <- interactive
	return nil
}

func TestSuspender(t *testing.T) {
	address := privateBus(t)
	server := connection(t, address)
	fake := suspendingLogind{suspended: make(chan bool, 1)}
	for objectPath, object := range map[dbus.ObjectPath]any{path + "/session/_1": sessionClass("user"), path + "/session/_2": sessionClass("manager")} {
		if err := server.Export(object, objectPath, "org.freedesktop.DBus.Properties"); err != nil {
			t.Fatal(err)
		}
	}
	if err := server.Export(fake, path, manager); err != nil {
		t.Fatal(err)
	}
	if _, err := server.RequestName(service, 0); err != nil {
		t.Fatal(err)
	}
	suspender := NewSuspender(func() (*dbus.Conn, error) { return dbus.Connect(address) })
	obstacles, err := suspender.Obstacles(t.Context())
	if want := []string{"ada is logged in", "the program apt forbids it: an installation"}; err != nil || !slices.Equal(obstacles, want) {
		t.Errorf("%q, %v", obstacles, err)
	}
	if err := suspender.Suspend(t.Context(), time.Time{}); err != nil || <-fake.suspended {
		t.Errorf("suspend: %v", err)
	}
	fake.refusal = dbus.NewError("org.freedesktop.DBus.Error.InteractiveAuthorizationRequired", nil)
	if err := server.Export(fake, path, manager); err != nil {
		t.Fatal(err)
	}
	if err := suspender.Suspend(t.Context(), time.Time{}); !errors.Is(err, errNotAllowed) {
		t.Errorf("without the right: %v", err)
	}
}
