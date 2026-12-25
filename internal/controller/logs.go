package controller

import (
	"context"
	"crypto/rand"
	"errors"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// logStream passes the output of one workload from an agent to one reader.
type logStream struct {
	nodeID string
	data   chan *pb.SendStreamRequest
	// failure is set before data closes when the agent broke the stream off.
	failure error
	ended   chan struct{} // closes when the reader is gone
}

// StreamLogs asks the agent for a stream and forwards it. A slow reader slows the agent down.
func (s workloadService) StreamLogs(ctx context.Context, request *connect.Request[pb.StreamLogsRequest], stream *connect.ServerStream[pb.StreamLogsResponse]) error {
	nodeID, key, err := s.logSource(ctx, request.Msg.GetWorkloadId())
	if err != nil {
		return err
	}
	id := rand.Text()
	open := &logStream{nodeID: nodeID, data: make(chan *pb.SendStreamRequest), ended: make(chan struct{})}
	s.fleet.addLogs(id, open)
	defer s.fleet.removeLogs(id)
	defer close(open.ended)
	tail := min(max(request.Msg.GetTail(), 0), 10_000)
	err = s.fleet.send(nodeID, &pb.SessionResponse{Message: &pb.SessionResponse_OpenStream{OpenStream: &pb.OpenStream{
		StreamId: id, WorkloadId: key, Follow: request.Msg.GetFollow(), Tail: tail,
	}}})
	if err != nil {
		return connect.NewError(connect.CodeUnavailable, err)
	}
	disconnected := s.fleet.disconnected(nodeID)
	for {
		select {
		case <-ctx.Done():
			s.fleet.send(nodeID, &pb.SessionResponse{Message: &pb.SessionResponse_CloseStream{CloseStream: &pb.CloseStream{StreamId: id}}})
			return ctx.Err()
		case <-disconnected:
			return connect.NewError(connect.CodeUnavailable, errNotConnected)
		case part, more := <-open.data:
			if !more && open.failure != nil {
				return connect.NewError(connect.CodeUnavailable, errors.New("the agent ended the stream"))
			}
			if !more {
				return nil
			}
			if part.GetError() != "" {
				return connect.NewError(connect.CodeFailedPrecondition, errors.New(part.GetError()))
			}
			if err := stream.Send(&pb.StreamLogsResponse{Data: part.GetData(), Stderr: part.GetStderr()}); err != nil {
				return err
			}
		}
	}
}

// logSource returns the node of a managed or an observed container and its key on that node.
func (s workloadService) logSource(ctx context.Context, id string) (nodeID, key string, err error) {
	isVM := false
	err = s.store.Read(ctx, func(tx *store.Tx) error {
		workload, _, err := s.workload(ctx, tx, id, store.RoleOperator)
		if err == nil {
			nodeID, key, isVM = workload.NodeID, id, workload.Intent.IsVM()
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		observed, node, err := s.findObserved(ctx, tx, id, store.RoleOperator)
		nodeID, key, isVM = node.ID, observed.Workload.Key, observed.Workload.Kind == model.DiscoveredVM
		return err
	})
	if err == nil && isVM {
		err = invalid("a VM keeps its own logs. Use fk ssh")
	}
	return nodeID, key, err
}

// SendStream receives the output from the agent.
func (s agentService) SendStream(ctx context.Context, stream *connect.ClientStream[pb.SendStreamRequest]) (*connect.Response[pb.SendStreamResponse], error) {
	node, err := s.approvedNode(ctx)
	if err != nil {
		return nil, err
	}
	var open *logStream
	for stream.Receive() {
		if open == nil {
			if open = s.fleet.takeLogs(stream.Msg().GetStreamId(), node.ID); open == nil {
				return nil, connect.NewError(connect.CodeNotFound, errors.New("nobody reads this stream"))
			}
			defer func() {
				open.failure = stream.Err()
				close(open.data)
			}()
		}
		select {
		case open.data <- stream.Msg():
		case <-open.ended:
			return nil, connect.NewError(connect.CodeCanceled, errors.New("the reader is gone"))
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return connect.NewResponse(&pb.SendStreamResponse{}), stream.Err()
}

func (f *fleet) addLogs(id string, stream *logStream) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.logs[id] = stream
}

func (f *fleet) removeLogs(id string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	delete(f.logs, id)
}

// takeLogs returns a stream once, and only to the node that it was opened for.
func (f *fleet) takeLogs(id, nodeID string) *logStream {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	stream := f.logs[id]
	if stream == nil || stream.nodeID != nodeID {
		return nil
	}
	delete(f.logs, id)
	return stream
}

// disconnected returns a channel that closes when the current session of the node ends.
func (f *fleet) disconnected(nodeID string) <-chan struct{} {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if node := f.nodes[nodeID]; node != nil && node.session != nil {
		return node.session.ended
	}
	closed := make(chan struct{})
	close(closed)
	return closed
}
