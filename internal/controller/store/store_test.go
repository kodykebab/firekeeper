package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/model"
)

func newStore(t *testing.T) (*Store, Node) {
	t.Helper()
	store, err := Create(filepath.Join(t.TempDir(), "firekeeper.db"), model.Authority{ID: "home", Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	var node Node
	write(t, store, func(tx *Tx) error {
		if err := tx.SaveInvite(Invite{SecretHash: identity.SecretHash([]byte("n")), Kind: InviteNode, Name: "arch", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			return err
		}
		node, err = tx.EnrollNode([]byte("n"), "", newKey(t))
		return err
	})
	return store, node
}

func newKey(t *testing.T) identity.PublicKey {
	t.Helper()
	key, err := identity.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return key.Public()
}

func write(t *testing.T, store *Store, operation func(*Tx) error) {
	t.Helper()
	if err := store.Write(context.Background(), "test", operation); err != nil {
		t.Fatal(err)
	}
}

func intent(generation uint64, desired model.DesiredState) model.Intent {
	return model.Intent{
		WorkloadID: "w1", Stack: "notes", Name: "web", Generation: generation, Desired: desired,
		StopTimeout: model.Duration(time.Second), Container: &model.Container{Image: "a", MemoryBytes: 1},
	}
}

func TestRequestRunsOnce(t *testing.T) {
	store, node := newStore(t)
	apply := func(id, content string) (string, error) {
		var job string
		err := store.Change(context.Background(), Request{Actor: "mac", ID: id, Content: []byte(content)}, &job, func(tx *Tx) (err error) {
			if err := tx.SaveStack(Stack{Name: "notes", NodeID: node.ID}, 0); err != nil {
				return err
			}
			job, err = tx.SaveIntent(intent(1, model.DesiredRunning), "apply")
			return err
		})
		return job, err
	}
	first, err := apply("r1", "a")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := apply("r1", "a"); err != nil || again != first {
		t.Fatalf("the repeat gave job %q and %v, want %q", again, err, first)
	}
	if _, err := apply("r1", "b"); !errors.Is(err, ErrRequestReused) {
		t.Fatalf("another request with the same ID: %v", err)
	}
	if _, err := apply("r2", "a"); !errors.Is(err, ErrVersion) {
		t.Fatalf("a second new stack with the same name: %v", err)
	}
	write(t, store, func(tx *Tx) error {
		jobs, err := tx.Jobs(JobFilter{})
		if len(jobs) != 1 {
			t.Errorf("%d jobs", len(jobs))
		}
		var saved string
		if err := tx.SavedReply("r2", &saved); !errors.Is(err, ErrNotFound) {
			t.Errorf("the refused request left a record: %v", err)
		}
		return err
	})
}

func TestVersionConflict(t *testing.T) {
	store, node := newStore(t)
	stack := Stack{Name: "notes", NodeID: node.ID}
	write(t, store, func(tx *Tx) error { return tx.SaveStack(stack, 0) })
	write(t, store, func(tx *Tx) error { return tx.SaveStack(stack, 1) })
	if err := store.Write(context.Background(), "", func(tx *Tx) error { return tx.SaveStack(stack, 1) }); !errors.Is(err, ErrVersion) {
		t.Fatalf("got %v", err)
	}
}

func TestGenerationsAndJobs(t *testing.T) {
	store, node := newStore(t)
	var first, second string
	write(t, store, func(tx *Tx) (err error) {
		if err = tx.SaveStack(Stack{Name: "notes", NodeID: node.ID}, 0); err != nil {
			return err
		}
		first, err = tx.SaveIntent(intent(1, model.DesiredRunning), "apply")
		return err
	})
	if err := store.Write(context.Background(), "", func(tx *Tx) error {
		_, err := tx.SaveIntent(intent(3, model.DesiredRunning), "apply")
		return err
	}); !errors.Is(err, ErrVersion) {
		t.Fatalf("a generation was skipped: %v", err)
	}
	write(t, store, func(tx *Tx) (err error) {
		second, err = tx.SaveIntent(intent(2, model.DesiredRemoved), "remove")
		return err
	})
	write(t, store, func(tx *Tx) error {
		jobs, err := tx.Jobs(JobFilter{})
		if len(jobs) != 2 || jobs[0].ID != second || jobs[0].State != JobWaiting || jobs[1].State != JobSuperseded {
			t.Errorf("jobs: %+v", jobs)
		}
		if err := tx.SetJobState(first, JobSucceeded, "", ""); !errors.Is(err, ErrNotFound) {
			t.Errorf("a finished job changed: %v", err)
		}
		return err
	})
	write(t, store, func(tx *Tx) error { return tx.DeleteWorkload(intent(2, model.DesiredRemoved)) })
	write(t, store, func(tx *Tx) error {
		if _, err := tx.Stack("notes"); !errors.Is(err, ErrNotFound) {
			t.Errorf("the empty stack stayed: %v", err)
		}
		return nil
	})
}

// TestInvitations covers used, expired and repeated tokens.
func TestInvitations(t *testing.T) {
	store, _ := newStore(t)
	enroll := func(secret string, key identity.PublicKey) error {
		return store.Write(context.Background(), "", func(tx *Tx) error {
			_, err := tx.EnrollDevice([]byte(secret), "mac", key)
			return err
		})
	}
	write(t, store, func(tx *Tx) error {
		return errors.Join(
			tx.SaveInvite(Invite{SecretHash: identity.SecretHash([]byte("good")), Kind: InviteDevice, Role: RoleAdmin, ExpiresAt: time.Now().Add(time.Hour)}),
			tx.SaveInvite(Invite{SecretHash: identity.SecretHash([]byte("old")), Kind: InviteDevice, Role: RoleAdmin, ExpiresAt: time.Now().Add(-time.Second)}),
			tx.SaveInvite(Invite{SecretHash: identity.SecretHash([]byte("node")), Kind: InviteNode, ExpiresAt: time.Now().Add(time.Hour)}),
		)
	})
	key := newKey(t)
	if err := enroll("good", key); err != nil {
		t.Fatal(err)
	}
	if err := enroll("good", key); err != nil {
		t.Errorf("the same device could not repeat its enrollment: %v", err)
	}
	for _, secret := range []string{"good", "old", "node", "unknown"} {
		if err := enroll(secret, newKey(t)); !errors.Is(err, ErrInvitation) {
			t.Errorf("%s: got %v", secret, err)
		}
	}
	err := store.Write(context.Background(), "", func(tx *Tx) error {
		device, err := tx.DeviceByKey(key)
		if err != nil {
			return err
		}
		return tx.RemoveDevice(device.ID)
	})
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("the last admin was removed: %v", err)
	}
}

func TestTrimKeepsUnfinishedJobs(t *testing.T) {
	store, node := newStore(t)
	write(t, store, func(tx *Tx) error {
		tx.now = time.Now().Add(-100 * 24 * time.Hour)
		if err := errors.Join(tx.SaveStack(Stack{Name: "notes", NodeID: node.ID}, 0), tx.AddEvent(Event{Kind: "old"})); err != nil {
			return err
		}
		_, err := tx.SaveIntent(intent(1, model.DesiredRunning), "apply")
		return err
	})
	write(t, store, func(tx *Tx) error { return tx.Trim() })
	write(t, store, func(tx *Tx) error {
		jobs, _ := tx.Jobs(JobFilter{})
		events, _ := tx.Events(EventFilter{})
		if len(jobs) != 1 || len(events) != 0 {
			t.Errorf("%d jobs and %d events", len(jobs), len(events))
		}
		return nil
	})
}

func TestTrimKeepsTheSleepOfANode(t *testing.T) {
	store, _ := newStore(t)
	fellAsleep := time.Now().Add(-100 * 24 * time.Hour)
	write(t, store, func(tx *Tx) error {
		tx.now = fellAsleep
		return errors.Join(tx.AddEvent(Event{Kind: "node.connected", Node: "attic"}), tx.AddEvent(Event{Kind: "node.sleep", Node: "attic"}),
			tx.AddEvent(Event{Kind: "node.sleep", Node: "arch"}), tx.AddEvent(Event{Kind: "node.connected", Node: "arch"}))
	})
	write(t, store, func(tx *Tx) error { return tx.Trim() })
	write(t, store, func(tx *Tx) error {
		attic, err := tx.AnnouncedSleep("attic")
		arch, archErr := tx.AnnouncedSleep("arch")
		if milliseconds(attic) != milliseconds(fellAsleep) || !arch.IsZero() {
			t.Errorf("attic sleeps since %s, and arch since %s", attic, arch)
		}
		return errors.Join(err, archErr)
	})
}
