package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

func TestNextBackup(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, time.March, day, hour, minute, 0, 0, berlin)
	}
	for _, test := range []struct {
		name               string
		last, failed, want time.Time
	}{
		{"no backup yet", time.Time{}, time.Time{}, time.Time{}},
		{"the first one failed", time.Time{}, at(3, 12, 0), at(3, 13, 0)},
		{"the same day", at(3, 1, 0), time.Time{}, at(3, 3, 0)},
		{"the next day", at(3, 3, 0), time.Time{}, at(4, 3, 0)},
		{"by hand in the evening", at(3, 22, 0), time.Time{}, at(4, 3, 0)},
		{"after a failure", at(3, 3, 0), at(4, 3, 10), at(4, 4, 10)},
		{"a failure by hand before the time", at(3, 3, 0), at(3, 12, 0), at(4, 3, 0)},
		{"an old failure", at(4, 4, 10), at(4, 3, 10), at(5, 3, 0)},
		{"the short day in spring", at(28, 3, 0), time.Time{}, at(29, 3, 0)},
	} {
		plan := model.StackBackup{At: "03:00"}
		status := model.BackupStatus{FailedAt: test.failed, FailedPlan: plan.Digest()}
		if !test.last.IsZero() {
			status.Backups = []model.Backup{{At: test.last.UTC()}}
		}
		if got := nextBackup(plan, status, at(1, 0, 0)); !got.Equal(test.want) {
			t.Errorf("%s: %v, want %v", test.name, got, test.want)
		}
	}
}

// TestNewPlanEndsTheWait covers a user who corrects the plan, and a target whose address came late.
func TestNewPlanEndsTheWait(t *testing.T) {
	now := time.Date(2026, time.March, 4, 12, 0, 0, 0, time.UTC)
	plan := model.StackBackup{At: "03:00"}
	status := model.BackupStatus{FailedAt: now, FailedPlan: plan.Digest()}
	if next := nextBackup(plan, status, now); !next.After(now) {
		t.Errorf("the same plan runs again at %v", next)
	}
	plan.Dumps = map[string][]string{"db": {"pg_dump"}}
	if next := nextBackup(plan, status, now); next.After(now) {
		t.Errorf("the new plan waits until %v", next)
	}
}

func TestPauseHasALimit(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	released := make(chan struct{}, 2)
	p := &pause{limit: 20 * time.Millisecond, exceeded: cancel}
	if err := p.begin(func() (func() error, error) { return func() error { released <- struct{}{}; return nil }, nil }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("the containers stay frozen")
	}
	<-ctx.Done()
	// A helper that finishes late must not count.
	if err := p.end(); err == nil || !strings.Contains(err.Error(), "freeze_limit") || context.Cause(ctx).Error() != err.Error() {
		t.Errorf("the end: %v, the cause: %v", err, context.Cause(ctx))
	}
	if len(released) > 0 {
		t.Error("a second thaw")
	}
}

func TestLastText(t *testing.T) {
	var text lastText
	for _, part := range []string{"wrong", strings.Repeat("a", 3000), "the end"} {
		if written, err := text.Write([]byte(part)); written != len(part) || err != nil || text.Len() > 1024 || !strings.HasSuffix(text.String(), part[max(0, len(part)-1024):]) {
			t.Errorf("%d bytes written, %v, %d kept", written, err, text.Len())
		}
	}
}

// TestPauseEndsDuringFreeze covers a freeze that ends only after the limit.
func TestPauseEndsDuringFreeze(t *testing.T) {
	_, cancel := context.WithCancelCause(t.Context())
	p := &pause{limit: time.Hour, exceeded: cancel}
	released := 0
	err := p.begin(func() (func() error, error) {
		p.giveUp()
		return func() error { released++; return errors.New("gone") }, nil
	})
	if err == nil || released != 1 {
		t.Errorf("%v, released %d times", err, released)
	}
}
