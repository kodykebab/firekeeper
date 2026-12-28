package agent

import (
	"context"
	"errors"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

// power stops new changes while the host goes to sleep or stops. One goroutine calls it.
type power struct {
	*Agent
	awake chan struct{} // closes when the host resumes
}

// announcement asks the open session to announce the sleep and then to stay quiet.
type announcement struct {
	sent  chan struct{}
	awake <-chan struct{}
}

// Sleep implements logind.Handler.
func (p *power) Sleep(ctx context.Context) {
	p.engine.Pause(model.ReasonHostSleeping)
	p.awake = make(chan struct{})
	announced := announcement{make(chan struct{}), p.awake}
	select {
	case p.sleeping <- announced:
	case <-ctx.Done(): // no session is open
		return
	}
	select {
	case <-announced.sent:
	case <-ctx.Done():
	}
}

// Wake implements logind.Handler.
func (p *power) Wake() {
	if p.awake != nil {
		close(p.awake)
		p.awake = nil
	}
	if p.suspender != nil {
		p.suspender.Resumed()
	}
	p.engine.Resume()
	p.observer.Refresh()
	p.reconnect()
}

// Shutdown implements logind.Handler.
func (p *power) Shutdown(ctx context.Context) { p.engine.PrepareForStop(ctx) }

// announce tells the controller about the sleep. A report after it would tell the controller that the host is
// awake. The session ends after the resume, because its connection is probably dead.
func (s *session) announce(ctx context.Context, announced announcement) error {
	err := s.send(&pb.SessionRequest{Message: &pb.SessionRequest_SleepAnnounced{SleepAnnounced: &pb.SleepAnnounced{At: wire.FromTime(time.Now())}}})
	close(announced.sent)
	if err != nil {
		return err
	}
	// A new session before the sleep would also tell the controller that the host is awake, so a lost connection waits too.
	select {
	case <-announced.awake:
		return errors.New("the host resumed")
	case <-ctx.Done():
		return ctx.Err()
	}
}
