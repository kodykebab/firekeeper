package agent

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/snapshot"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const snapshotTimeout = 10 * time.Minute

func snapshotDirectory(path string) snapshot.Directory {
	return snapshot.Directory{Path: filepath.Join(path, "snapshots"), Keep: 5}
}

// ExportSnapshot copies the newest controller snapshot. It stays encrypted.
func ExportSnapshot(path string, to io.Writer) (at time.Time, err error) {
	snapshots := snapshotDirectory(path)
	if at, err = snapshots.Newest(); err != nil {
		return at, err
	}
	if at.IsZero() {
		return at, errors.New("this node has no controller snapshot yet")
	}
	file, err := snapshots.Open(at)
	if err != nil {
		return at, err
	}
	defer file.Close()
	_, err = io.Copy(to, file)
	return at, err
}

// sendIntents answers a controller that compares its history with this node.
func (s *session) sendIntents(ctx context.Context, requestID string) error {
	intents, err := s.store.Intents(ctx)
	if err != nil {
		return err
	}
	secrets, err := s.store.Secrets(ctx)
	if err != nil {
		return err
	}
	message := &pb.SavedIntents{RequestId: requestID, Workloads: wire.FromIntents(intents), SecretVersions: map[string]uint64{}}
	for name, secret := range secrets {
		message.SecretVersions[name] = secret.Version
	}
	return s.send(&pb.SessionRequest{Message: &pb.SessionRequest_SavedIntents{SavedIntents: message}})
}

// fetchSnapshot downloads a snapshot without blocking the session. The controller offers it
// again when this fails.
func (s *session) fetchSnapshot(ctx context.Context, at time.Time) {
	select {
	case s.fetching <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-s.fetching }()
		ctx, cancel := context.WithTimeout(ctx, snapshotTimeout)
		defer cancel()
		if err := s.saveSnapshot(ctx, at); err != nil && ctx.Err() == nil {
			s.log.Warn("cannot save the controller snapshot", "error", err)
		}
	}()
}

func (s *session) saveSnapshot(ctx context.Context, at time.Time) error {
	stream, err := s.service.FetchSnapshot(ctx, connect.NewRequest(&pb.FetchSnapshotRequest{At: wire.FromTime(at)}))
	if err != nil {
		return err
	}
	defer stream.Close()
	return s.snapshots.Save(at, &snapshotReader{stream: stream})
}

// snapshotReader joins the parts of a download.
type snapshotReader struct {
	stream *connect.ServerStreamForClient[pb.FetchSnapshotResponse]
	part   []byte
}

func (r *snapshotReader) Read(to []byte) (int, error) {
	for len(r.part) == 0 {
		if !r.stream.Receive() {
			if err := r.stream.Err(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		r.part = r.stream.Msg().GetData()
	}
	size := copy(to, r.part)
	r.part = r.part[size:]
	return size, nil
}
