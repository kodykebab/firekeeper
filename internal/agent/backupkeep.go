package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"

	"github.com/kodykebab/firekeeper/internal/backup"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

var errNoRepository = errors.New("this node keeps no such backups, or the other node may not use them")

// dialer connects to the node that keeps a repository.
func (b *backups) dialer(node model.BackupNode, path string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		return tunnel.OpenBackup(ctx, b.key, tunnel.Node{Key: node.Key, Addresses: node.Addresses}, path)
	}
}

// forNode returns a repository in a directory of this host.
func (b *backups) forNode(node identity.PublicKey, path string) (http.Handler, error) {
	kept, err := b.kept(node, path)
	if err != nil {
		return nil, err
	}
	// The controller can take the right back, and a disk can disappear, while the connection is open.
	return backup.Store{Directory: kept.Volume.Directory, Path: path, Problem: func() string {
		if _, err := b.kept(node, path); err != nil {
			return err.Error()
		}
		return b.checkVolume(kept.Volume)
	}}, nil
}

func (b *backups) kept(node identity.PublicKey, path string) (model.KeptRepository, error) {
	plan, err := b.store.BackupPlan(context.Background())
	if err != nil {
		return model.KeptRepository{}, err
	}
	for _, kept := range plan.Kept {
		if kept.Path == path && slices.ContainsFunc(kept.NodeKeys, func(key []byte) bool { return node.Equal(key) }) {
			return kept, nil
		}
	}
	return model.KeptRepository{}, errNoRepository
}

// sendBackups tells the controller about a change of the backups.
func (s *session) sendBackups(ctx context.Context) error {
	report, err := s.backups.report(ctx)
	if err != nil {
		return err
	}
	content, err := json.Marshal(report)
	if err != nil || bytes.Equal(content, s.sentBackups) {
		return err
	}
	s.sentBackups = content
	return s.send(&pb.SessionRequest{Message: &pb.SessionRequest_BackupReport{BackupReport: &pb.BackupReport{Content: content}}})
}
