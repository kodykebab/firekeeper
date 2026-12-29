// Package backup copies volumes into encrypted repositories and back. The work runs in a helper container, because
// the agent has no right to read the files of an app.
package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"runtime/debug"
	"syscall"

	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	// Command is the hidden command of the agent that runs Main.
	Command = "work-on-volumes"
	// MemoryBytes is the memory limit of the helper.
	MemoryBytes = 512 << 20
	// VolumeDirectory holds the volumes in the helper, each one under its name.
	VolumeDirectory = "/volumes"
	// SocketDirectory holds the socket that leads to the agent.
	SocketDirectory = "/agent"
	socketName      = "agent.sock"
)

// Job is the work of one helper. One of its parts is set.
type Job struct {
	Repository model.BackupRepository `json:"repository"`
	Create     *CreateJob             `json:"create,omitempty"`
	Restore    *RestoreJob            `json:"restore,omitempty"`
	Swap       *SwapJob               `json:"swap,omitempty"`
	Discard    *DiscardJob            `json:"discard,omitempty"`
	Extract    *ExtractJob            `json:"extract,omitempty"`
	Clear      *ClearJob              `json:"clear,omitempty"`
	Read       *ReadJob               `json:"read,omitempty"`
}

// CreateJob makes one backup.
type CreateJob struct {
	ID       string     `json:"id"`
	Volumes  []string   `json:"volumes"`
	Dumps    []string   `json:"dumps"`
	Manifest string     `json:"manifest"`
	Keep     model.Keep `json:"keep"`
}

// ClearJob deletes everything in the target directory.
type ClearJob struct{}

// Result is what a helper reports at its end.
type Result struct {
	Error string `json:"error,omitempty"`
	// Backups are all backups in the repository, the newest first.
	Backups []model.Backup `json:"backups,omitempty"`
	// Listed answers a ReadJob for a directory.
	Listed *model.BackupFiles `json:"listed,omitempty"`
}

// Helper does one job for the agent.
type Helper struct {
	// Root is where the directories of the helper are. It is empty in a container.
	Root  string
	agent agentClient
}

func (h *Helper) socket() string { return filepath.Join(h.Root, SocketDirectory, socketName) }

// Run gets the job from the agent, does it and reports the result. It stops when the agent is gone.
func (h *Helper) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	h.agent = dialAgent(h.socket())
	defer h.agent.http.CloseIdleConnections()
	response, err := h.agent.call(ctx, http.MethodGet, "/job", nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var job Job
	if err := json.NewDecoder(response.Body).Decode(&job); err != nil {
		return err
	}
	// The agent keeps this response open until it no longer needs the helper.
	go func() {
		io.Copy(io.Discard, response.Body)
		cancel()
	}()
	result, err := h.do(ctx, job)
	if err != nil {
		result.Error = err.Error()
	}
	content, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return h.agent.tell(ctx, "/result", bytes.NewReader(content))
}

func (h *Helper) do(ctx context.Context, job Job) (Result, error) {
	switch {
	case job.Create != nil:
		return h.create(ctx, job.Repository, *job.Create)
	case job.Restore != nil:
		return Result{}, h.restore(ctx, job.Repository, *job.Restore)
	case job.Swap != nil:
		return Result{}, h.swap(*job.Swap)
	case job.Discard != nil:
		return Result{}, h.discard(*job.Discard)
	case job.Extract != nil:
		return Result{}, h.extract(ctx, job.Repository, *job.Extract)
	case job.Clear != nil:
		return Result{}, h.clear()
	case job.Read != nil:
		return h.read(ctx, job.Repository, *job.Read)
	}
	return Result{}, errors.New("the helper does not know this job")
}

// Main runs a helper in its container.
func Main(ctx context.Context) error {
	debug.SetMemoryLimit(MemoryBytes * 3 / 4)
	// The apps of the host come first.
	if err := syscall.Setpriority(syscall.PRIO_PGRP, 0, 19); err != nil {
		return err
	}
	return (&Helper{}).Run(ctx)
}

// StatusError is an answer of the agent that is not a success.
type StatusError struct {
	Code    int
	Message string
}

func (e StatusError) Error() string { return e.Message }

// agentClient sends requests to the agent.
type agentClient struct{ http *http.Client }

func dialAgent(socket string) agentClient {
	return agentClient{&http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}}
}

func (c agentClient) tell(ctx context.Context, path string, body io.Reader) error {
	response, err := c.call(ctx, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	return response.Body.Close()
}

func (c agentClient) call(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, "http://agent"+path, body)
	if err != nil {
		return nil, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusOK {
		return response, nil
	}
	defer response.Body.Close()
	message, err := io.ReadAll(io.LimitReader(response.Body, 4096))
	if err != nil {
		return nil, err
	}
	if len(message) == 0 {
		message = fmt.Appendf(nil, "%s %s: %s", method, path, response.Status)
	}
	return nil, StatusError{response.StatusCode, string(message)}
}
