package store

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/sqlite"
)

func TestOldChannelRecipients(t *testing.T) {
	path := filepath.Join(t.TempDir(), "previous.db")
	before := slices.IndexFunc(migrations, func(s string) bool { return strings.Contains(s, "CREATE TABLE problem_channels") })
	db, err := sqlite.Create(path, migrations[:before])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO channels(name,content,sent_at) VALUES ('phone',x'01',1);
INSERT INTO problems VALUES ('node/a','{"reported":true}'),('node/b','{}'),('disk/a','{"reported":true}');
INSERT INTO messages(channel,content,created_at) VALUES ('phone','{"id":"pending"}',1)`); err != nil {
		t.Fatal(err)
	}
	if err := sqlite.Close(db); err != nil {
		t.Fatal(err)
	}
	current, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer current.Close()
	write(t, current, func(tx *Tx) error {
		channels, err := tx.Channels()
		if err != nil {
			return err
		}
		if len(channels) != 1 || channels[0].Filter.ErrorsOnly || len(channels[0].Filter.Categories)+len(channels[0].Filter.Stacks) != 0 {
			t.Fatal("old channel no longer gets everything")
		}
		if err := tx.SaveChannel("new", []byte("new")); err != nil {
			return err
		}
		for id, want := range map[string][]string{"node/a": {"phone"}, "node/b": nil, "disk/a": nil} {
			got, err := tx.Recipients(id)
			if err != nil {
				return err
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s recipients %v, want %v", id, got, want)
			}
		}
		waiting, err := tx.WaitingMessages()
		if err != nil {
			return err
		}
		if len(waiting) != 1 || waiting[0].ID != "pending" {
			t.Fatal("lost an old message")
		}
		if err := tx.RemoveChannel("phone"); err != nil {
			return err
		}
		if err := tx.SaveChannel("phone", []byte("replacement")); err != nil {
			return err
		}
		if err := tx.SaveDelivery(waiting[0], "late failure"); err != nil {
			return err
		}
		channels, err = tx.Channels()
		if err != nil {
			return err
		}
		for _, ch := range channels {
			if ch.Problem != "" {
				t.Errorf("old delivery changed replacement: %s", ch.Problem)
			}
		}
		return nil
	})
}
