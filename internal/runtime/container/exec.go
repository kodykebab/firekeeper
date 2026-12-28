package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/runtime"
)

const (
	// The runtime holds back the first detach key. By default this is Ctrl-P, which shells use for their history.
	detachKeys = "ctrl-^,ctrl-@"
	// hangupTimeout covers the signal and the end of the command.
	hangupTimeout = 5 * time.Second
	exitPoll      = 20 * time.Millisecond
)

// Exec implements runtime.Containers.
func (d *Driver) Exec(ctx context.Context, id string, request runtime.ExecRequest) (int, error) {
	if _, err := d.running(ctx, id); err != nil {
		return 0, err
	}
	created, err := d.client.ExecCreate(ctx, id, client.ExecCreateOptions{
		Cmd: request.Command, TTY: request.Terminal, DetachKeys: detachKeys, AttachStdin: true, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return 0, err
	}
	attached, err := d.client.ExecAttach(ctx, created.ID, client.ExecAttachOptions{TTY: request.Terminal})
	if err != nil {
		return 0, err
	}
	defer attached.Close()
	defer context.AfterFunc(ctx, attached.Close)()
	go func() {
		if _, err := io.Copy(attached.Conn, request.Input); err == nil {
			attached.CloseWrite()
		}
	}()
	go d.resize(ctx, created.ID, request.Sizes)
	if request.Terminal {
		_, err = io.Copy(request.Output, attached.Reader)
	} else {
		_, err = stdcopy.StdCopy(request.Output, request.ErrorOutput, attached.Reader)
	}
	if err == nil {
		var exitCode int
		if exitCode, err = d.exitCode(ctx, created.ID); err == nil {
			return exitCode, nil
		}
	}
	// The runtime lets the command run on when nobody listens to it any more.
	return 0, errors.Join(err, d.hangUp(context.WithoutCancel(ctx), id, created.ID))
}

func (d *Driver) resize(ctx context.Context, execID string, sizes <-chan runtime.TerminalSize) {
	for {
		select {
		case <-ctx.Done():
			return
		case size := <-sizes:
			// A command that ended has no terminal, and a wrong size harms nothing.
			d.client.ExecResize(ctx, execID, client.ExecResizeOptions{Height: uint(size.Rows), Width: uint(size.Columns)})
		}
	}
}

// exitCode waits for the end of a command. The output can end before it.
func (d *Driver) exitCode(ctx context.Context, execID string) (int, error) {
	for {
		state, err := d.execState(ctx, execID)
		if err != nil || !state.Running {
			return state.ExitCode, err
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(exitPoll):
		}
	}
}

type execState struct {
	Running  bool
	ExitCode int
	PID      int `json:"Pid"`
}

// execState reads the state of a command. The client library cannot, because Podman returns the detach keys as text
// where the library expects base64.
func (d *Driver) execState(ctx context.Context, execID string) (state execState, err error) {
	dial := d.client.Dialer()
	connection := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://runtime/exec/"+execID+"/json", nil)
	if err != nil {
		return state, err
	}
	response, err := connection.Do(request)
	if err != nil {
		return state, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return state, fmt.Errorf("read the state of the command: %s", response.Status)
	}
	return state, json.NewDecoder(response.Body).Decode(&state)
}

// hangUp tells a command that its user is gone, as SSH does. The agent may not signal the processes of a root
// container itself, so a shell inside the container does it.
func (d *Driver) hangUp(ctx context.Context, id, execID string) error {
	ctx, cancel := context.WithTimeout(ctx, hangupTimeout)
	defer cancel()
	state, err := d.execState(ctx, execID)
	if err != nil || !state.Running {
		return err
	}
	processID, err := processInContainer(state.PID)
	if err != nil {
		return err
	}
	// Podman gives a command without a terminal no process group of its own.
	signal := fmt.Sprintf("kill -HUP -%s 2>/dev/null || kill -HUP %s", processID, processID)
	created, err := d.client.ExecCreate(ctx, id, client.ExecCreateOptions{Cmd: []string{"sh", "-c", signal}})
	if err != nil {
		return err
	}
	if _, err := d.client.ExecStart(ctx, created.ID, client.ExecStartOptions{Detach: true}); err != nil {
		return fmt.Errorf("the command continues in the container: %w", err)
	}
	if _, err := d.exitCode(ctx, execID); err != nil {
		return fmt.Errorf("the command ignores the hangup signal and continues: %w", err)
	}
	return nil
}

// processInContainer translates a process ID of the host.
func processInContainer(processID int) (string, error) {
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", processID))
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(status)) {
		if identifiers, found := strings.CutPrefix(line, "NSpid:"); found {
			fields := strings.Fields(identifiers)
			return fields[len(fields)-1], nil
		}
	}
	return "", errors.New("the kernel shows no process ID of the container")
}
