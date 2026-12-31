package controller

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/metrics"
	"github.com/kodykebab/firekeeper/internal/model"
)

func TestObservedMemory(t *testing.T) {
	now := time.Now()
	history, err := metricstore.Open(filepath.Join(t.TempDir(), "metrics.db"), now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	database, err := store.Create(filepath.Join(t.TempDir(), "firekeeper.db"), model.Authority{ID: "home", Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	c := &Controller{metrics: history}
	err = database.Write(t.Context(), actorController, func(tx *store.Tx) error {
		key, err := identity.NewKey()
		if err != nil {
			return err
		}
		invite := store.Invite{SecretHash: identity.SecretHash([]byte("n")), Kind: store.InviteNode, Name: "arch", ExpiresAt: now.Add(time.Hour)}
		if err := tx.SaveInvite(invite); err != nil {
			return err
		}
		node, err := tx.EnrollNode([]byte("n"), "", key.Public())
		if err != nil {
			return err
		}
		sample := metrics.Frame{"unlimited": {"memory.peak": metrics.Value(300)}, "stranger": {"memory.peak": metrics.Value(7000)}}
		content, err := sample.Encode()
		if err != nil {
			return err
		}
		if err := history.AddLive(node.ID, now.Add(-time.Minute), content); err != nil {
			return err
		}
		for _, workload := range []model.Discovered{
			{Key: "limited", State: model.ObservedRunning, MemoryLimitBytes: 1000},
			{Key: "unlimited", State: model.ObservedRunning},
			{Key: "new", State: model.ObservedRunning},
			{Key: "gone", State: model.ObservedMissing, MemoryLimitBytes: 5000},
		} {
			if err := tx.SaveObserved(store.Observed{ID: workload.Key, NodeID: node.ID, Workload: workload, SeenAt: now}); err != nil {
				return err
			}
		}
		if got, missing, err := c.observedMemory(t.Context(), tx, node.ID, nil); err != nil || got != 1300 || !missing {
			t.Errorf("observed memory: %d, %v", got, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
