package controller

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"connectrpc.com/connect"
	"filippo.io/age"
	"filippo.io/age/agessh"
	"golang.org/x/crypto/ssh"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/snapshot"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	recoveryFile = "recovery.pub"
	copyFile     = "copy.db"

	snapshotCheck      = time.Minute
	snapshotMaximumAge = 24 * time.Hour
	snapshotMinimumAge = 10 * time.Minute
	snapshotPart       = 256 << 10
)

// snapshotContent is everything that a restore needs. It leaves out metrics and Tailscale.
type snapshotContent struct {
	CreatedAt     time.Time
	Configuration Configuration
	Database      []byte
	Key           []byte
	SecretKey     []byte
	Recovery      []byte
}

// snapshotter writes the encrypted snapshots of the controller.
type snapshotter struct {
	files      snapshot.Directory
	recipients []age.Recipient
	// making allows one snapshot at a time.
	making sync.Mutex
	// lastEvent is the newest event in the last snapshot. A restart forgets it.
	lastEvent uint64
}

func newSnapshotter(directory string, key identity.Key) (*snapshotter, error) {
	content, err := os.ReadFile(filepath.Join(directory, recoveryFile))
	if err != nil {
		return nil, err
	}
	recovery, err := age.ParseX25519Recipient(string(bytes.TrimSpace(content)))
	if err != nil {
		return nil, err
	}
	public, err := ssh.NewPublicKey(ed25519.PublicKey(key.Public()))
	if err != nil {
		return nil, err
	}
	own, err := agessh.NewEd25519Recipient(public)
	if err != nil {
		return nil, err
	}
	return &snapshotter{
		files:      snapshot.Directory{Path: filepath.Join(directory, "snapshots"), Keep: 1},
		recipients: []age.Recipient{recovery, own},
	}, nil
}

// keepSnapshots makes a snapshot every day, and soon after a change.
func (c *Controller) keepSnapshots(ctx context.Context) {
	check := time.NewTicker(snapshotCheck)
	defer check.Stop()
	for {
		if err := c.snapshotIfDue(ctx, time.Now()); err != nil && ctx.Err() == nil {
			c.log.Error("cannot make a snapshot", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-check.C:
		}
	}
}

func (c *Controller) snapshotIfDue(ctx context.Context, now time.Time) error {
	c.snapshots.making.Lock()
	defer c.snapshots.making.Unlock()
	newest, err := c.snapshots.files.Newest()
	if err != nil {
		return err
	}
	lastEvent, err := c.lastEvent(ctx)
	if err != nil {
		return err
	}
	age := now.Sub(newest)
	changed := lastEvent != c.snapshots.lastEvent
	// The age is negative after a correction of the clock.
	if !newest.IsZero() && age < snapshotMaximumAge && !(changed && (age < 0 || age >= snapshotMinimumAge)) {
		return nil
	}
	return c.makeNewest(ctx, now, newest, lastEvent)
}

// TakeSnapshot makes a snapshot now. A repeat only makes another one, so no request record is needed.
func (s nodeService) TakeSnapshot(ctx context.Context, _ *connect.Request[pb.TakeSnapshotRequest], stream *connect.ServerStream[pb.TakeSnapshotResponse]) error {
	at, err := s.snapshotNow(ctx)
	if err != nil {
		return err
	}
	if err := stream.Send(&pb.TakeSnapshotResponse{At: wire.FromTime(at)}); err != nil {
		return err
	}
	return s.sendSnapshot(at, func(data []byte) error { return stream.Send(&pb.TakeSnapshotResponse{Data: data}) })
}

func (c *Controller) snapshotNow(ctx context.Context) (at time.Time, err error) {
	c.snapshots.making.Lock()
	defer c.snapshots.making.Unlock()
	newest, err := c.snapshots.files.Newest()
	if err != nil {
		return at, err
	}
	lastEvent, err := c.lastEvent(ctx)
	if err != nil {
		return at, err
	}
	if err := c.makeNewest(ctx, time.Now(), newest, lastEvent); err != nil {
		return at, err
	}
	return c.snapshots.files.Newest()
}

func (c *Controller) lastEvent(ctx context.Context) (last uint64, err error) {
	err = c.store.Read(ctx, func(tx *store.Tx) (err error) {
		last, err = tx.LastEvent()
		return err
	})
	return last, err
}

// makeNewest makes a snapshot that is newer than the last one, also after a correction of the clock.
func (c *Controller) makeNewest(ctx context.Context, now, newest time.Time, lastEvent uint64) error {
	at := now
	if !now.After(newest) {
		at = newest.Add(time.Millisecond)
	}
	if err := c.makeSnapshot(ctx, at); err != nil {
		return err
	}
	c.snapshots.lastEvent = lastEvent
	return nil
}

func (c *Controller) makeSnapshot(ctx context.Context, at time.Time) error {
	directory := c.configuration.Directory
	path := filepath.Join(directory, copyFile)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	defer os.Remove(path)
	if err := c.store.Copy(ctx, path); err != nil {
		return err
	}
	content := snapshotContent{CreatedAt: at, Configuration: c.configuration}
	for name, target := range content.files(copyFile) {
		var err error
		if *target, err = os.ReadFile(filepath.Join(directory, name)); err != nil {
			return err
		}
	}
	var sealed bytes.Buffer
	if err := content.seal(&sealed, c.snapshots.recipients); err != nil {
		return err
	}
	return c.snapshots.files.Save(at, &sealed)
}

// files maps the name of each file to its content.
func (s *snapshotContent) files(database string) map[string]*[]byte {
	return map[string]*[]byte{database: &s.Database, keyFile: &s.Key, secretKeyFile: &s.SecretKey, recoveryFile: &s.Recovery}
}

func (s *snapshotContent) seal(to io.Writer, recipients []age.Recipient) error {
	encrypted, err := age.Encrypt(to, recipients...)
	if err != nil {
		return err
	}
	compressed := gzip.NewWriter(encrypted)
	return errors.Join(json.NewEncoder(compressed).Encode(s), compressed.Close(), encrypted.Close())
}

func openSnapshot(from io.Reader, identity age.Identity) (content snapshotContent, err error) {
	decrypted, err := age.Decrypt(from, identity)
	if err != nil {
		return content, err
	}
	expanded, err := gzip.NewReader(decrypted)
	if err != nil {
		return content, err
	}
	return content, json.NewDecoder(expanded).Decode(&content)
}

// FetchSnapshot sends an encrypted snapshot to an agent.
func (s agentService) FetchSnapshot(ctx context.Context, request *connect.Request[pb.FetchSnapshotRequest], stream *connect.ServerStream[pb.FetchSnapshotResponse]) error {
	if _, err := s.approvedNode(ctx); err != nil {
		return err
	}
	return s.sendSnapshot(wire.ToTime(request.Msg.GetAt()), func(data []byte) error { return stream.Send(&pb.FetchSnapshotResponse{Data: data}) })
}

func (c *Controller) sendSnapshot(at time.Time, send func([]byte) error) error {
	file, err := c.snapshots.files.Open(at)
	if errors.Is(err, os.ErrNotExist) {
		return connect.NewError(connect.CodeNotFound, errors.New("a newer snapshot replaced this one"))
	}
	if err != nil {
		return err
	}
	defer file.Close()
	part := make([]byte, snapshotPart)
	for {
		size, err := file.Read(part)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := send(part[:size]); err != nil {
			return err
		}
	}
}
