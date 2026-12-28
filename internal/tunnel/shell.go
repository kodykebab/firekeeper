package tunnel

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

const (
	shellProtocol = "firekeeper-shell/1"
	// aliveInterval is how often the node checks that the device is still there.
	aliveInterval = 15 * time.Second
	maximumFrame  = 32 << 10
)

// defaultShell is the command of a request without one.
var defaultShell = []string{"sh", "-c", "command -v bash >/dev/null 2>&1 && exec bash; exec sh"}

// ErrShell means that the node could not run the command, or that it lost sight of it.
var ErrShell = errors.New("the shell ended")

// A shell sends frames in both directions: one byte for the kind, two for the length, and the content.
type frameKind byte

const (
	frameInput frameKind = iota // an empty one ends the input
	frameSize
	frameOutput // an empty one only checks the connection
	frameErrorOutput
	frameExit
	frameProblem
)

type shellRequest struct {
	Ticket   identity.SignedTicket `json:"ticket"`
	Command  []string              `json:"command,omitempty"`
	Terminal bool                  `json:"terminal,omitempty"`
}

type frames struct {
	net.Conn
	mutex sync.Mutex
}

func (f *frames) send(kind frameKind, content []byte) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	_, err := f.Conn.Write(append(binary.BigEndian.AppendUint16([]byte{byte(kind)}, uint16(len(content))), content...))
	return err
}

func (f *frames) receive() (frameKind, []byte, error) {
	var header [3]byte
	if _, err := io.ReadFull(f.Conn, header[:]); err != nil {
		return 0, nil, err
	}
	content := make([]byte, binary.BigEndian.Uint16(header[1:]))
	_, err := io.ReadFull(f.Conn, content)
	return frameKind(header[0]), content, err
}

func (f *frames) sendJSON(kind frameKind, value any) error {
	content, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return f.send(kind, content)
}

// frameWriter sends everything as frames of one kind.
type frameWriter struct {
	to   *frames
	kind frameKind
}

func (w frameWriter) Write(data []byte) (written int, err error) {
	for len(data) > 0 {
		part := data[:min(len(data), maximumFrame)]
		if err := w.to.send(w.kind, part); err != nil {
			return written, err
		}
		written += len(part)
		data = data[len(part):]
	}
	return written, nil
}

// Shell is one command that runs in a workload, as the device sees it.
type Shell struct{ frames *frames }

// OpenShell starts a command with a ticket for a shell. Without a command, the node starts a shell of the container.
func OpenShell(ctx context.Context, key identity.Key, agent identity.PublicKey, addresses []string, ticket identity.SignedTicket, terminal bool, command []string) (*Shell, error) {
	connection, err := connect(ctx, key, agent, addresses, shellProtocol, shellRequest{ticket, command, terminal}, answerTimeout)
	if err != nil {
		return nil, err
	}
	return &Shell{&frames{Conn: connection}}, nil
}

// Write sends input to the command.
func (s *Shell) Write(data []byte) (int, error) {
	return frameWriter{s.frames, frameInput}.Write(data)
}

// CloseInput tells the command that no more input comes.
func (s *Shell) CloseInput() error { return s.frames.send(frameInput, nil) }

// Resize passes on the size of the terminal.
func (s *Shell) Resize(size runtime.TerminalSize) error { return s.frames.sendJSON(frameSize, size) }

// Close ends the command, unless it ended already.
func (s *Shell) Close() error { return s.frames.Close() }

// Output copies the output until the command ends, and returns its exit code.
func (s *Shell) Output(output, errorOutput io.Writer) (exitCode int, err error) {
	for {
		kind, content, err := s.frames.receive()
		if err != nil {
			return 0, fmt.Errorf("%w: the connection to the node broke: %w", ErrShell, err)
		}
		switch kind {
		case frameOutput:
			_, err = output.Write(content)
		case frameErrorOutput:
			_, err = errorOutput.Write(content)
		case frameExit:
			return exitCode, json.Unmarshal(content, &exitCode)
		case frameProblem:
			return 0, fmt.Errorf("%w: %s", ErrShell, content)
		}
		if err != nil {
			return 0, err
		}
	}
}

// serveShell runs one command for a device and returns when it ended.
func (s *Server) serveShell(ctx context.Context, connection *tls.Conn, device identity.PublicKey) error {
	var request shellRequest
	if err := receive(connection, &request); err != nil {
		return err
	}
	ticket, err := s.check(request.Ticket, device, true)
	if err == nil {
		err = s.useOnce(request.Ticket)
	}
	var container string
	if err == nil {
		connection.SetDeadline(time.Now().Add(answerTimeout))
		waking, cancel := context.WithTimeout(ctx, WakeTimeout)
		defer cancel()
		var done func()
		if container, done, err = s.Awake(waking, ticket.WorkloadID); err == nil {
			defer done()
		}
	}
	if err != nil {
		return errors.Join(err, send(connection, reply{Error: err.Error()}))
	}
	if err := send(connection, reply{}); err != nil {
		return err
	}
	connection.SetDeadline(time.Time{})
	if len(request.Command) == 0 {
		request.Command = defaultShell
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.add(Session{ID: uuid.NewString(), Device: device, WorkloadID: ticket.WorkloadID, Shell: true}, cancel)()
	log := s.log.With("device", device.Fingerprint(), "workload", ticket.WorkloadID)
	log.Info("a shell is open")
	both := &frames{Conn: connection}
	input, sizes := readShell(both, cancel)
	defer input.Close()
	go func() {
		for ctx.Err() == nil {
			if both.send(frameOutput, nil) != nil {
				cancel()
			}
			select {
			case <-ctx.Done():
			case <-time.After(aliveInterval):
			}
		}
	}()
	exitCode, err := s.Exec(ctx, container, runtime.ExecRequest{
		Command: request.Command, Terminal: request.Terminal, Input: input, Sizes: sizes,
		Output: frameWriter{both, frameOutput}, ErrorOutput: frameWriter{both, frameErrorOutput},
	})
	log.Info("a shell ended", "error", err)
	if err != nil {
		return both.send(frameProblem, []byte(err.Error()))
	}
	return both.sendJSON(frameExit, exitCode)
}

// readShell passes the frames of the device on. The end of the connection ends the command.
func readShell(from *frames, gone context.CancelFunc) (*io.PipeReader, <-chan runtime.TerminalSize) {
	input, toInput := io.Pipe()
	sizes := make(chan runtime.TerminalSize, 1)
	go func() {
		// The end of the input comes last, or a cut input looks complete to the command.
		defer toInput.Close()
		defer gone()
		for {
			kind, content, err := from.receive()
			switch {
			case err != nil:
				return
			case kind == frameInput && len(content) == 0:
				toInput.Close()
			case kind == frameInput:
				toInput.Write(content) // fails after the end of the command, which needs no more input
			case kind == frameSize:
				var size runtime.TerminalSize
				if json.Unmarshal(content, &size) != nil {
					return
				}
				select {
				case <-sizes: // only the newest size counts
				default:
				}
				sizes <- size
			}
		}
	}()
	return input, sizes
}

// useOnce refuses a ticket that already opened a shell, because each shell is one entry in the events.
func (s *Server) useOnce(ticket identity.SignedTicket) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for signature, at := range s.used {
		if time.Since(at) > 2*identity.TicketLifetime {
			delete(s.used, signature)
		}
	}
	if _, used := s.used[string(ticket.Signature)]; used {
		return errors.New("the ticket was already used")
	}
	s.used[string(ticket.Signature)] = time.Now()
	return nil
}
