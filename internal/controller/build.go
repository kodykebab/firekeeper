package controller

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const buildOpenTimeout = 15 * time.Second

// build passes the source of one app to a node, and the log and the result back.
type build struct {
	id, nodeID, workloadID string
	hasTests, testsOnly    bool
	// A stop still belongs to the original build settings after an edit.
	configuration string

	size    int                   // of the source so far
	archive chan []byte           // closes after the last part
	output  chan *pb.BuildRequest // closes when the agent sends nothing more
	failed  chan error            // holds the first problem with the source or the start
	taken   chan struct{}         // closes when the agent opens its stream
	ended   chan struct{}         // closes when the caller is gone or has the result
	log     buildLog
}

func (b *build) fail(err error) {
	select {
	case b.failed <- err:
	default:
	}
}

// receiveArchive reads the source from the caller. It ends with the stream.
func (b *build) receiveArchive(stream *deployStream) {
	for {
		message, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			close(b.archive)
			return
		}
		if err != nil {
			b.fail(fmt.Errorf("%w: %w", errCallerGone, err))
			return
		}
		if err := b.pass(message.GetArchive()); err != nil {
			b.fail(err)
			return
		}
	}
}

var (
	errTooLarge   = invalid("the source is larger than %d MiB. Add a .dockerignore file", maximumArchive>>20)
	errBuildEnded = errors.New("the build ended")
	errCallerGone = errors.New("the source did not arrive")
	errBusy       = errors.New("another build runs for this workload or on this node. Try again when it is complete")
)

// failedBuild is the reason that the node gives. The same source fails again.
type failedBuild string

func (f failedBuild) Error() string { return string(f) }

// stoppedBuild is the recorded reason for a user stop.
type stoppedBuild string

func (s stoppedBuild) Error() string { return string(s) }

// pass gives a part of the source to the node. Only one goroutine calls it.
func (b *build) pass(part []byte) error {
	if b.size += len(part); b.size > maximumArchive {
		return errTooLarge
	}
	select {
	case b.archive <- part:
		return nil
	case <-b.ended:
		return errBuildEnded
	}
}

// openBuild asks an agent to build. A workload has one build at a time, and so has a node.
func (f *fleet) openBuild(ctx context.Context, node store.Node, intent model.Intent, tests *pb.BuildTests, testsOnly bool) (*build, error) {
	open := &build{
		id: rand.Text(), nodeID: node.ID, workloadID: intent.WorkloadID, hasTests: tests != nil, testsOnly: testsOnly, archive: make(chan []byte), output: make(chan *pb.BuildRequest),
		failed: make(chan error, 1), taken: make(chan struct{}), ended: make(chan struct{}), log: buildLog{more: make(chan struct{})},
	}
	if testsOnly {
		open.configuration = pullTestSource(intent)
	} else {
		open.configuration = sourceOf(intent)
	}
	if err := f.reserveBuild(ctx, open); err != nil {
		return nil, err
	}
	request := &pb.OpenBuild{BuildId: open.id, WorkloadId: open.workloadID, Limits: wire.FromBuildLimits(node.BuildLimits), Tests: tests}
	message := &pb.SessionResponse{}
	if testsOnly {
		message.Message = &pb.SessionResponse_OpenTests{OpenTests: request}
	} else {
		source := intent.Container.Build
		request.Dockerfile, request.Buildpacks, request.Environment = source.Dockerfile, source.Buildpacks, source.Environment
		message.Message = &pb.SessionResponse_OpenBuild{OpenBuild: request}
	}
	err := f.send(node.ID, message)
	if err != nil {
		f.closeBuild(open)
		return nil, err
	}
	time.AfterFunc(buildOpenTimeout, func() {
		select {
		case <-open.taken:
		default:
			open.fail(connect.NewError(connect.CodeUnavailable, errors.New("the node did not start the build")))
		}
	})
	return open, nil
}

// reserveBuild lets a deploy interrupt a test and waits for the controller to release its slot.
func (f *fleet) reserveBuild(ctx context.Context, open *build) error {
	ctx, cancel := context.WithTimeout(ctx, buildOpenTimeout)
	defer cancel()
	for {
		f.mutex.Lock()
		var conflict *build
		for _, other := range f.running {
			if other.workloadID == open.workloadID || other.nodeID == open.nodeID {
				if open.testsOnly || !other.testsOnly {
					f.mutex.Unlock()
					return errBusy
				}
				conflict = other
			}
		}
		if conflict == nil {
			f.running[open.id] = open
			f.mutex.Unlock()
			return nil
		}
		f.mutex.Unlock()
		conflict.fail(errBusy)
		select {
		case <-conflict.ended:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (f *fleet) closeBuild(ended *build) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	delete(f.running, ended.id)
	close(ended.ended)
}

// takeBuild returns a build once, and only to the node that it was opened for.
func (f *fleet) takeBuild(id, nodeID string) *build {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	open := f.running[id]
	if open == nil || open.nodeID != nodeID {
		return nil
	}
	select {
	case <-open.taken:
		return nil
	default:
		close(open.taken)
		return open
	}
}

// build returns a build that runs, or nil.
func (f *fleet) build(id string) *build {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.running[id]
}

func (f *fleet) builds(nodeID string) bool {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	for _, open := range f.running {
		if open.nodeID == nodeID {
			return true
		}
	}
	return false
}

// Build connects the agent with the caller of Deploy.
func (s agentService) Build(ctx context.Context, stream *connect.BidiStream[pb.BuildRequest, pb.BuildResponse]) error {
	node, err := s.approvedNode(ctx)
	if err != nil {
		return err
	}
	first, err := stream.Receive()
	if err != nil {
		return err
	}
	open := s.fleet.takeBuild(first.GetBuildId(), node.ID)
	if open == nil {
		return connect.NewError(connect.CodeNotFound, errors.New("nobody waits for this build"))
	}
	defer close(open.output)
	var sender sync.WaitGroup
	defer sender.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sender.Go(func() { sendArchive(ctx, stream, open) })
	received, failed := make(chan *pb.BuildRequest), make(chan error, 1)
	go func() {
		for {
			message, err := stream.Receive()
			if err != nil {
				failed <- err
				return
			}
			select {
			case received <- message:
			case <-ctx.Done():
				return
			}
		}
	}()
	errGone := connect.NewError(connect.CodeCanceled, errors.New("the caller is gone"))
	for {
		var message *pb.BuildRequest
		select {
		case message = <-received:
		case err := <-failed:
			return err
		case <-open.ended:
			return errGone // the agent can still wait for the source
		}
		if message.GetImage() != "" && message.GetImage() != model.BuiltImage(open.workloadID, model.ImageDigest(message.GetImage())) {
			return connect.NewError(connect.CodeInvalidArgument, errors.New("the image belongs to another workload"))
		}
		select {
		case open.output <- message:
		case <-open.ended:
			return errGone
		case <-ctx.Done():
			return ctx.Err()
		}
		if message.GetImage() != "" || message.GetError() != "" || open.testsOnly && message.GetTested() {
			return nil
		}
	}
}

func sendArchive(ctx context.Context, stream *connect.BidiStream[pb.BuildRequest, pb.BuildResponse], open *build) {
	for {
		select {
		case part, more := <-open.archive:
			if err := stream.Send(&pb.BuildResponse{Archive: part, Complete: !more}); err != nil || !more {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}
