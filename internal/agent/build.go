package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	// reportTimeout is how long the stream of a build stays open after its time limit.
	reportTimeout = time.Minute
	// slotTimeout lets a build end that nobody waits for any more.
	slotTimeout = 10 * time.Second
)

func (s *session) saveImageRegistry(ctx context.Context, message *pb.ImageRegistry) error {
	err := s.store.SaveImageRegistry(ctx, model.ImageRegistry{
		NodeKey: message.GetNodeKey(), Addresses: message.GetAddresses(), AllowedNodeKeys: message.GetAllowedNodeKeys(),
	})
	if err != nil {
		return err
	}
	if message.GetComplete() {
		go s.images.clean(message.GetNeededImages())
	}
	return nil
}

// build runs one build and sends its result. The end of the stream or of the session cancels it.
func (s *session) build(ctx context.Context, request *pb.OpenBuild, testsOnly bool) {
	limits := wire.ToBuildLimits(request.GetLimits()).OrDefault(s.host.MemoryBytes)
	ctx, cancel := context.WithTimeout(ctx, limits.Time+reportTimeout)
	defer cancel()
	stream := s.service.Build(ctx)
	defer stream.CloseResponse()
	if err := stream.Send(&pb.BuildRequest{BuildId: request.GetBuildId()}); err != nil {
		s.log.Warn("a build did not start", "error", err)
		return
	}
	wanted, unwanted := context.WithCancel(ctx)
	defer unwanted()
	archive := &archiveReader{stream: stream, unwanted: unwanted, ended: make(chan struct{})}
	last := &pb.BuildRequest{}
	select {
	case s.building <- struct{}{}:
		building, stop := context.WithTimeout(wanted, limits.Time)
		defer stop()
		digest, err := s.testAndBuild(building, request, testsOnly, runtime.BuildRequest{
			WorkloadID: request.GetWorkloadId(), ID: request.GetBuildId(), Dockerfile: request.GetDockerfile(), Buildpacks: request.GetBuildpacks(), Environment: request.GetEnvironment(),
			Archive: archive, Log: buildLog{stream}, MemoryBytes: limits.MemoryBytes,
		})
		<-s.building
		switch {
		case err != nil && errors.Is(building.Err(), context.DeadlineExceeded):
			last.Error = fmt.Sprintf("the build took longer than %s. An admin can change the limit with `fk node build-limits`", model.Duration(limits.Time))
		case err != nil:
			last.Error = err.Error()
		case testsOnly:
			last.Tested = true
		default:
			last.Image, last.Tested = model.BuiltImage(request.GetWorkloadId(), digest), request.GetTests() != nil
		}
	case <-time.After(slotTimeout):
		last.Error = "the node already builds another app"
	}
	s.log.Info("a build ended", "workload", request.GetWorkloadId(), "image", last.GetImage(), "error", last.GetError())
	if err := errors.Join(stream.Send(last), stream.CloseRequest()); err != nil && ctx.Err() == nil {
		s.log.Warn("the result of a build got lost", "error", err)
		return
	}
	archive.waitForEnd()
}

// testAndBuild builds only when the tests succeed. Both get the same source.
func (s *session) testAndBuild(ctx context.Context, request *pb.OpenBuild, testsOnly bool, build runtime.BuildRequest) (digest string, err error) {
	if testsOnly && request.GetTests() == nil {
		return "", errors.New("no tests were requested")
	}
	if tests := request.GetTests(); tests != nil {
		saved, size, err := s.saveArchive(build.Archive)
		if err != nil {
			return "", fmt.Errorf("save the source for the tests: %w", err)
		}
		defer saved.Close()
		err = s.containers.Test(ctx, runtime.TestRequest{
			Prepare: func(ctx context.Context) error { return s.startDatabases(ctx, tests, build.Log) },
			Image:   tests.GetImage(), Commands: tests.GetCommands(), Environment: tests.GetEnvironment(),
			// The client of the runtime closes a file that it gets.
			Archive: io.NewSectionReader(saved, 0, size), Log: build.Log, MemoryBytes: build.MemoryBytes,
		})
		if err != nil || testsOnly {
			return "", err
		}
		build.Archive = io.NewSectionReader(saved, 0, size)
	}
	return s.containers.Build(ctx, build)
}

func (s *session) startDatabases(ctx context.Context, tests *pb.BuildTests, log io.Writer) error {
	needed := wire.ToNodeIntent(&pb.NodeIntent{Workloads: tests.GetDatabases(), Secrets: tests.GetSecrets()})
	secrets := map[string]model.Secret{}
	for _, secret := range needed.Secrets {
		secrets[secret.Name] = secret
	}
	var databases []model.Intent
	for _, encoded := range needed.Workloads {
		database, err := encoded.Decode()
		if err != nil {
			return err
		}
		fmt.Fprintln(log, "Starting an empty copy of", database.Name)
		databases = append(databases, database)
	}
	if err := s.engine.StartTestDatabases(ctx, databases, secrets); err != nil {
		return fmt.Errorf("start the databases of the tests: %w", err)
	}
	return nil
}

// saveArchive returns a file without a name, so nothing is left when the agent dies.
func (s *session) saveArchive(archive io.Reader) (*os.File, int64, error) {
	file, err := os.CreateTemp(s.directory, "source-")
	if err != nil {
		return nil, 0, err
	}
	err = os.Remove(file.Name())
	size, copyErr := io.Copy(file, archive)
	if err = errors.Join(err, copyErr); err != nil {
		file.Close()
		return nil, 0, err
	}
	return file, size, nil
}

type buildStream = connect.BidiStreamForClient[pb.BuildRequest, pb.BuildResponse]

type buildLog struct{ stream *buildStream }

func (l buildLog) Write(data []byte) (int, error) {
	return len(data), l.stream.Send(&pb.BuildRequest{Log: data})
}

// archiveReader joins the parts of the archive.
type archiveReader struct {
	stream *buildStream
	// unwanted cancels the build when the stream ends after the archive.
	unwanted context.CancelFunc
	ended    chan struct{}
	// mutex is needed because the client of the runtime can still read after a build failed.
	mutex    sync.Mutex
	part     []byte
	complete bool
}

func (r *archiveReader) Read(to []byte) (int, error) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for len(r.part) == 0 {
		if r.complete {
			return 0, io.EOF
		}
		response, err := r.stream.Receive()
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			return 0, err
		}
		r.part, r.complete = response.GetArchive(), response.GetComplete()
		if r.complete {
			go r.watch()
		}
	}
	size := copy(to, r.part)
	r.part = r.part[size:]
	return size, nil
}

// watch cancels the build when the controller ends the stream. Otherwise a build that prints nothing would continue.
func (r *archiveReader) watch() {
	defer close(r.ended)
	defer r.unwanted()
	r.receiveRest()
}

// waitForEnd waits until the controller took the result. An earlier cancel could overtake it.
func (r *archiveReader) waitForEnd() {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if r.complete {
		<-r.ended
		return
	}
	r.receiveRest()
}

func (r *archiveReader) receiveRest() {
	for {
		if _, err := r.stream.Receive(); err != nil {
			return
		}
	}
}
