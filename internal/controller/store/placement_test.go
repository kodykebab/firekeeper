package store

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/sqlite"
)

func TestPlacementUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	before := slices.IndexFunc(migrations, func(s string) bool { return strings.Contains(s, "ADD COLUMN placement") })
	db, err := sqlite.Create(path, migrations[:before])
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO meta(one,authority_id,epoch) VALUES(1,'home',1);
INSERT INTO nodes (id,name,public_key,approved,created_at,epoch) VALUES ('n','base',x'00',1,1,1);
INSERT INTO stacks(name,node_id,revision) VALUES('notes','n',7)`); err != nil {
		t.Fatal(err)
	}
	if err := sqlite.Close(db); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Read(t.Context(), func(tx *Tx) error {
		n, err := tx.Node("base")
		if err != nil {
			return err
		}
		stack, err := tx.Stack("notes")
		if err != nil {
			return err
		}
		strategy, err := tx.Strategy()
		if strategy != "balanced" || len(n.Labels) != 0 || stack.Revision != 7 || stack.Placement.Strategy != "" {
			t.Error("old placement changed")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
