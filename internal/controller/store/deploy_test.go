package store

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/sqlite"
)

func newWorkload(t *testing.T) *Store {
	store, node := newStore(t)
	write(t, store, func(tx *Tx) error {
		if err := tx.SaveStack(Stack{Name: "notes", NodeID: node.ID}, 0); err != nil {
			return err
		}
		_, err := tx.SaveIntent(intent(1, model.DesiredRunning), "apply")
		return err
	})
	return store
}

func deploysOf(t *testing.T, store *Store) (deploys []Deploy) {
	t.Helper()
	if err := store.Read(context.Background(), func(tx *Tx) (err error) {
		deploys, err = tx.Deploys("w1")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return deploys
}

func TestDeploysKeepTheImagesForARollback(t *testing.T) {
	store := newWorkload(t)
	build := func(id, image, problem string) {
		write(t, store, func(tx *Tx) error { return tx.StartDeploy(Deploy{ID: id, WorkloadID: "w1", Node: "arch"}) })
		write(t, store, func(tx *Tx) error {
			return tx.EndDeploy(Deploy{ID: id, WorkloadID: "w1", Node: "arch", Image: image, Problem: problem}, []byte("log of "+id))
		})
	}
	for number := range 8 {
		build(fmt.Sprint("good", number), fmt.Sprint("image", number), "")
	}
	build("again", "image5", "")
	for number := range 30 {
		build(fmt.Sprint("bad", number), "", fmt.Sprint("problem ", number))
	}
	deploys := deploysOf(t, store)
	if images := RollbackImages(deploys); !slices.Equal(images, []string{"image5", "image7", "image6", "image4", "image3"}) {
		t.Errorf("the images for a rollback are %v", images)
	}
	if len(deploys) != keptDeploys+keptImages || deploys[0].ID != "bad29" || deploys[0].Actor != "test" || deploys[0].EndedAt.IsZero() {
		t.Errorf("%d deploys, the newest is %+v", len(deploys), deploys[0])
	}
	if err := store.Read(context.Background(), func(tx *Tx) error {
		log, err := tx.DeployLog("again")
		if string(log) != "log of again" {
			t.Errorf("the log is %q", log)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestARepeatedFailureIsOneDeploy(t *testing.T) {
	store := newWorkload(t)
	for number, attempt := range []struct{ commit, problem string }{{"a", "offline"}, {"a", "offline"}, {"a", "broken"}, {"b", "broken"}, {"b", ""}, {"b", ""}} {
		deploy := Deploy{ID: fmt.Sprint(number), WorkloadID: "w1", Source: &DeployedCommit{ID: attempt.commit}}
		write(t, store, func(tx *Tx) error { return tx.StartDeploy(deploy) })
		if deploy.Problem = attempt.problem; attempt.problem == "" {
			deploy.Image = "image"
		}
		write(t, store, func(tx *Tx) error { return tx.EndDeploy(deploy, nil) })
	}
	var ids []string
	for _, deploy := range deploysOf(t, store) {
		ids = append(ids, deploy.ID)
	}
	if text := strings.Join(ids, ""); text != "54321" {
		t.Errorf("the deploys are %s", text)
	}
}

// TestOldDeploys opens a database from before every build was a deploy.
func TestOldDeploys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	before := slices.IndexFunc(migrations, func(migration string) bool { return strings.Contains(migration, "old_deploys") })
	old, err := sqlite.Create(path, migrations[:before])
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"INSERT INTO nodes (id, name, public_key, approved, created_at, epoch) VALUES ('n1', 'arch', x'00', 1, 1, 1)",
		"INSERT INTO stacks (name, node_id, revision) VALUES ('notes', 'n1', 1)",
		"INSERT INTO workloads (id, stack, name, generation, hash, content) VALUES ('w1', 'notes', 'web', 1, '', x'00')",
		"INSERT INTO deploys (workload_id, image, actor, created_at) VALUES ('w1', 'one', 'mac', 1), ('w1', 'two', 'mac', 2)",
		"INSERT INTO commits (workload_id, content, log) VALUES ('w1', '{\"id\":\"a\"}', x'00')",
	} {
		if _, err := old.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := sqlite.Close(old); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	deploys := deploysOf(t, store)
	if len(deploys) != 2 || deploys[0].Image != "two" || deploys[0].Actor != "mac" || deploys[0].ID == "" || deploys[0].ID == deploys[1].ID {
		t.Errorf("the deploys are %+v", deploys)
	}
}

func TestStoppedPullTestIgnoresLateSuccess(t *testing.T) {
	store := newWorkload(t)
	attempt := PullTest{Deploy: Deploy{ID: "run", WorkloadID: "w1", Source: &DeployedCommit{PullRequest: 7, ID: "head"}}}
	write(t, store, func(tx *Tx) error { return tx.StartPullTest(attempt) })
	stopped := attempt
	stopped.Stopped = true
	write(t, store, func(tx *Tx) error { return tx.EndPullTest(stopped, []byte("stopped")) })
	write(t, store, func(tx *Tx) error { return tx.EndPullTest(attempt, []byte("passed")) })
	write(t, store, func(tx *Tx) error {
		saved, err := tx.Deploy(attempt.ID)
		if err != nil {
			return err
		}
		log, err := tx.DeployLog(attempt.ID)
		if !saved.Stopped || string(log) != "stopped" {
			t.Errorf("late result replaced stop: %v, %q", saved, log)
		}
		return err
	})
}
