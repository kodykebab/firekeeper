package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

func message(t *testing.T, epoch uint64, intents ...model.Intent) model.NodeIntent {
	t.Helper()
	result := model.NodeIntent{Authority: model.Authority{ID: "home", Epoch: epoch}}
	for _, intent := range intents {
		encoded, err := model.NewEncodedIntent(intent)
		if err != nil {
			t.Fatal(err)
		}
		result.Workloads = append(result.Workloads, encoded)
	}
	return result
}

func intent(id string, generation uint64) model.Intent {
	return model.Intent{
		WorkloadID: id, Stack: "s", Name: id, Generation: generation, Desired: model.DesiredRunning,
		StopTimeout: model.Duration(time.Second), Container: &model.Container{Image: "a", MemoryBytes: 1},
	}
}

func TestAccept(t *testing.T) {
	ctx := context.Background()
	store, err := Create(filepath.Join(t.TempDir(), "agent.db"), model.Authority{ID: "home", Epoch: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Accept(ctx, message(t, 3, intent("a", 5), intent("b", 1))); err != nil {
		t.Fatal(err)
	}
	other := intent("a", 5)
	other.Container.Image = "b"
	stranger := message(t, 3, intent("a", 5), intent("b", 1))
	stranger.Authority.ID = "elsewhere"
	damaged := message(t, 3, intent("a", 6), intent("b", 1))
	damaged.Workloads[0].Hash = "0"
	for _, test := range []struct {
		name    string
		message model.NodeIntent
		want    error // nil means any error
	}{
		{"lower generation", message(t, 3, intent("a", 4), intent("b", 2)), ErrConflict},
		{"two contents of one generation", message(t, 3, other, intent("b", 2)), ErrConflict},
		{"missing workload", message(t, 3, intent("b", 2)), ErrConflict},
		{"old epoch", message(t, 2, intent("a", 6), intent("b", 2)), ErrOldEpoch},
		{"other authority", stranger, nil},
		{"damaged content", damaged, nil},
	} {
		err := store.Accept(ctx, test.message)
		if err == nil || test.want != nil && !errors.Is(err, test.want) {
			t.Errorf("%s: got %v, want %v", test.name, err, test.want)
		}
	}
	workloads, err := store.Workloads(ctx)
	if err != nil || len(workloads) != 2 || workloads[0].Intent.Generation != 5 || workloads[1].Intent.Generation != 1 {
		t.Fatalf("a refused message changed the store: %+v, %v", workloads, err)
	}
	if err := store.Accept(ctx, message(t, 4, intent("a", 5), intent("b", 2))); err != nil {
		t.Fatal(err)
	}
	if err := store.Accept(ctx, message(t, 3, intent("a", 5), intent("b", 2))); !errors.Is(err, ErrOldEpoch) {
		t.Fatalf("the replaced controller was accepted: %v", err)
	}
}
