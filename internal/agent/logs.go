package agent

import (
	"cmp"
	"context"
	"errors"
	"io"

	"connectrpc.com/connect"
	"golang.org/x/time/rate"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

const (
	maximumLogStreams = 4
	logBytesPerSecond = 1 << 20
	logPart           = 32 << 10
)

// openLogs starts to send the output of a workload. The answer to a refusal uses the same stream.
func (s *session) openLogs(ctx context.Context, request *pb.OpenStream) {
	session := ctx
	ctx, cancel := context.WithCancel(ctx)
	refusal, existing := "", ""
	statuses, _ := s.engine.Statuses()
	status := statuses[request.GetWorkloadId()]
	// After a failed update, a person looks for the reason and not for the old version.
	container := cmp.Or(status.FailedID, status.Instance.RuntimeID)
	if request.GetSettings() {
		existing = s.existingContainer(ctx, request.GetWorkloadId())
	}
	switch {
	case request.GetSettings() && existing == "":
		refusal = "the workload is no existing container"
	case len(s.logs) >= maximumLogStreams:
		refusal = "the agent already sends four log streams"
	case request.GetReadBackup() != nil:
		s.logs[request.GetStreamId()] = cancel
	case container == "" && !s.observer.Observes(request.GetWorkloadId()):
		refusal = "the workload has no container"
	default:
		s.logs[request.GetStreamId()] = cancel
	}
	go func() {
		defer cancel()
		if err := s.sendLogs(ctx, request, cmp.Or(existing, container), refusal); err != nil && ctx.Err() == nil {
			s.log.Warn("a stream ended", "error", err)
		}
		if refusal == "" {
			select {
			case s.logsEnded <- request.GetStreamId():
			case <-session.Done():
			}
		}
	}()
}

func (s *session) sendLogs(ctx context.Context, request *pb.OpenStream, container, refusal string) error {
	stream := s.service.SendStream(ctx)
	output := &logWriter{ctx: ctx, id: request.GetStreamId(), stream: stream, limit: rate.NewLimiter(logBytesPerSecond, logPart)}
	last := &pb.SendStreamRequest{StreamId: request.GetStreamId(), Error: refusal}
	if refusal == "" {
		read := s.containers.Logs
		switch {
		case request.GetSettings():
			read = s.settings
		case request.GetReadBackup() != nil:
			output.limit = rate.NewLimiter(rate.Inf, 0)
			read = func(ctx context.Context, _ string, _ bool, _ int, stdout, _ io.Writer) error {
				return s.backups.read(ctx, request.GetReadBackup(), stdout)
			}
		case container == "":
			container, read = request.GetWorkloadId(), s.observer.Logs
		}
		err := read(ctx, container, request.GetFollow(), int(request.GetTail()), output, errorWriter{output})
		if err != nil && !errors.Is(err, context.Canceled) {
			last.Error = err.Error()
		}
		last.Complete = err == nil
	}
	// This also opens the stream when the workload wrote nothing.
	err := stream.Send(last)
	_, closeErr := stream.CloseAndReceive()
	return errors.Join(err, closeErr)
}

// logWriter sends the standard output in parts, within the rate limit.
type logWriter struct {
	ctx    context.Context
	id     string
	stream *connect.ClientStreamForClient[pb.SendStreamRequest, pb.SendStreamResponse]
	limit  *rate.Limiter
}

func (w *logWriter) Write(data []byte) (int, error) { return w.write(data, false) }

func (w *logWriter) write(data []byte, stderr bool) (int, error) {
	written := 0
	for written < len(data) {
		part := data[written:min(written+logPart, len(data))]
		if err := w.limit.WaitN(w.ctx, len(part)); err != nil {
			return written, err
		}
		if err := w.stream.Send(&pb.SendStreamRequest{StreamId: w.id, Data: part, Stderr: stderr}); err != nil {
			return written, err
		}
		written += len(part)
	}
	return written, nil
}

// errorWriter marks the data as standard error.
type errorWriter struct{ *logWriter }

func (w errorWriter) Write(data []byte) (int, error) { return w.write(data, true) }
