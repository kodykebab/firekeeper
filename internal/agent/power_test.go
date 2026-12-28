package agent

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/engine"
	"github.com/kodykebab/firekeeper/internal/observe"
)

type countingHandler struct {
	slog.Handler
	messages int
}

func (h *countingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *countingHandler) Handle(context.Context, slog.Record) error {
	h.messages++
	return nil
}

// TestResumeConnectsAtOnce lets many sessions fail first, so the next one would wait for up to a minute.
func TestResumeConnectsAtOnce(t *testing.T) {
	directory := t.TempDir() // without a controller, each session fails
	synctest.Test(t, func(t *testing.T) {
		ended := &countingHandler{Handler: slog.DiscardHandler}
		a := &Agent{directory: directory, log: slog.New(ended), connectNow: make(chan struct{}, 1), engine: engine.New(engine.Options{}), observer: observe.New(observe.Options{})}
		go a.connect(t.Context())
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		before := ended.messages
		(&power{Agent: a}).Wake()
		synctest.Wait()
		if ended.messages != before+1 {
			t.Errorf("%d sessions right after the resume, not 1", ended.messages-before)
		}
	})
}
