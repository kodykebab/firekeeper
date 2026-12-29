package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wake"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	sleepCheckInterval = 5 * time.Second
	suspendTimeout     = 30 * time.Second
	// testAlarm is later than the time that the controller gives a wake test, so a failed test does not leave the host off.
	testAlarm = 3 * time.Minute
	// wakeLead keeps the host awake when a backup, a task or a call would wake it soon.
	wakeLead = 10 * time.Minute
	// maximumScanAge is two missed scans.
	maximumScanAge = 90 * time.Second
	// hostWakeTimeout is how long a visitor waits for a host that sleeps.
	hostWakeTimeout = 90 * time.Second
	// wakeDelay is how long a host may need to answer before a packet wakes it.
	wakeDelay = time.Second
)

// Suspender suspends the host.
type Suspender interface {
	// Obstacles names the people and the programs on the host that must not be disturbed.
	Obstacles(ctx context.Context) ([]string, error)
	// Suspend returns when the host begins to sleep. Its clock wakes it at the given time, unless that is zero.
	Suspend(ctx context.Context, wakeAt time.Time) error
	// Resumed forgets that time.
	Resumed()
}

// hostSleep decides when the host sleeps. It belongs to one session, because without a controller nobody may wake the
// host again. A new session starts to count from zero.
type hostSleep struct {
	policy    model.HostSleep
	obstacles []string
	// quietSince is zero while something needs the host.
	quietSince time.Time
	// suspending means that a request runs. Its error arrives in suspended.
	suspending, testing bool
	suspended           chan error
}

func (s *session) setSleepPolicy(ctx context.Context, message *pb.SleepPolicy) {
	s.sleep.policy = model.HostSleep{After: message.GetAfter().AsDuration(), Ignored: message.GetIgnored()}
	if s.sleep.policy.After == 0 {
		s.sleep.obstacles, s.sleep.quietSince = nil, time.Time{}
	}
	s.considerSleep(ctx)
}

// considerSleep suspends the host when nothing needed it for long enough.
func (s *session) considerSleep(ctx context.Context) {
	if s.sleep.policy.After == 0 || s.sleep.suspending {
		return
	}
	obstacles, wakeAt, err := s.sleepObstacles(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("cannot check whether the host may sleep", "error", err)
		}
		obstacles = []string{"the agent cannot check whether something needs the host. See its log"}
	}
	if !slices.Equal(s.sleep.obstacles, obstacles) {
		s.sleep.obstacles = obstacles
		s.publish()
	}
	now := time.Now()
	switch {
	case len(obstacles) > 0:
		s.sleep.quietSince = time.Time{}
	case s.sleep.quietSince.IsZero():
		s.sleep.quietSince = now
	case now.Sub(s.sleep.quietSince) >= s.sleep.policy.After:
		log := s.log
		if !wakeAt.IsZero() {
			log = log.With("wake_at", wakeAt)
		}
		log.Info("the host goes to sleep, because nothing needs it")
		s.suspend(ctx, wakeAt)
	}
}

func (s *session) testSuspend(ctx context.Context) error {
	if s.suspender == nil {
		return s.send(suspendFailed(errors.New("this agent cannot suspend its host")))
	}
	if s.sleep.suspending {
		return nil
	}
	s.sleep.testing = true
	s.log.Info("the host goes to sleep for a wake test")
	s.suspend(ctx, time.Now().Add(testAlarm))
	return nil
}

// suspend does not block, because the session must announce the sleep meanwhile.
func (s *session) suspend(ctx context.Context, wakeAt time.Time) {
	s.sleep.suspending = true
	go func() {
		ctx, cancel := context.WithTimeout(ctx, suspendTimeout)
		defer cancel()
		s.sleep.suspended <- s.suspender.Suspend(ctx, wakeAt)
	}()
}

// endSuspend handles the result of suspend. After a success, the announcement of the sleep ends the session.
func (s *session) endSuspend(err error) error {
	testing := s.sleep.testing
	s.sleep.suspending, s.sleep.testing, s.sleep.quietSince = false, false, time.Time{}
	if err == nil {
		return nil
	}
	s.log.Error("the host does not sleep", "error", err)
	if !testing {
		return nil
	}
	return s.send(suspendFailed(err))
}

func suspendFailed(err error) *pb.SessionRequest {
	return &pb.SessionRequest{Message: &pb.SessionRequest_SuspendFailed{SuspendFailed: &pb.SuspendFailed{Error: err.Error()}}}
}

// sleepObstacles names what needs the host now. Without obstacles, wakeAt is the time of the next backup, task or call, or zero.
func (s *session) sleepObstacles(ctx context.Context) (obstacles []string, wakeAt time.Time, err error) {
	if s.suspender == nil {
		return []string{"this agent cannot suspend its host"}, wakeAt, nil
	}
	holds, err := s.store.Holds(ctx)
	if err != nil {
		return nil, wakeAt, err
	}
	for reason := range holds {
		obstacles = append(obstacles, "the node has the hold "+string(reason))
	}
	slices.Sort(obstacles)
	busy, err := s.busyWorkloads(ctx)
	if err != nil {
		return nil, wakeAt, err
	}
	obstacles = append(obstacles, busy...)
	obstacles = append(obstacles, s.busyStrangers()...)
	if len(s.building) > 0 {
		obstacles = append(obstacles, "a build runs")
	}
	if len(s.access.Sessions())+len(s.logs) > 0 {
		obstacles = append(obstacles, "a device is connected to a workload")
	}
	waits, next, err := s.backups.next(ctx)
	if err != nil {
		return nil, wakeAt, err
	}
	statuses, _ := s.engine.Statuses()
	for _, status := range statuses {
		if status.Task == nil || status.Task.NextAt.IsZero() {
			continue
		}
		if time.Until(status.Task.NextAt) < wakeLead {
			obstacles = append(obstacles, "a task starts soon")
		}
		if wakeAt.IsZero() || status.Task.NextAt.Before(wakeAt) {
			wakeAt = status.Task.NextAt
		}
	}
	if call := s.calls.next(); !call.IsZero() {
		if time.Until(call) < wakeLead {
			obstacles = append(obstacles, "a call starts soon")
		}
		if wakeAt.IsZero() || call.Before(wakeAt) {
			wakeAt = call
		}
	}
	if waits || !next.IsZero() && time.Until(next) < wakeLead {
		obstacles = append(obstacles, "a backup or a restore runs or starts soon")
	}
	people, err := s.suspender.Obstacles(ctx)
	if err != nil {
		return nil, wakeAt, err
	}
	if !next.IsZero() && (wakeAt.IsZero() || next.Before(wakeAt)) {
		wakeAt = next
	}
	return append(obstacles, people...), wakeAt, nil
}

// busyWorkloads names the workloads of Firekeeper that are not asleep or stopped.
func (s *session) busyWorkloads(ctx context.Context) (busy []string, err error) {
	workloads, err := s.store.Workloads(ctx)
	if err != nil {
		return nil, err
	}
	statuses, problem := s.engine.Statuses()
	if problem != model.ReasonNone {
		busy = append(busy, "the node has the problem "+string(problem))
	}
	for _, workload := range workloads {
		status := statuses[workload.Intent.WorkloadID]
		rests := status.Converged && status.ObservedGeneration == workload.Intent.Generation && status.State != model.ObservedRunning
		if !workload.Finished && !rests {
			busy = append(busy, workload.Intent.Stack+"/"+workload.Intent.Name+" is not asleep")
		}
	}
	return busy, nil
}

// busyStrangers names the running workloads that Firekeeper does not manage. It must not stop them.
func (s *session) busyStrangers() (busy []string) {
	inventory := s.observer.Inventory()
	if model.Age(inventory.SampledAt) > maximumScanAge {
		return []string{"the agent does not know yet what else runs"}
	}
	for _, name := range inventory.Failed {
		busy = append(busy, name+" does not answer")
	}
	for _, workload := range inventory.Workloads {
		switch workload.State {
		case model.ObservedCreated, model.ObservedStopped, model.ObservedCrashed, model.ObservedMissing:
			continue
		}
		if !slices.Contains(s.sleep.policy.Ignored, workload.Name) {
			busy = append(busy, fmt.Sprintf("%s runs, and Firekeeper does not manage it", workload.Name))
		}
	}
	return busy
}

// next returns whether work for backups waits, and otherwise when the next backup is due, or zero.
func (b *backups) next(ctx context.Context) (waits bool, at time.Time, err error) {
	report, err := b.report(ctx)
	if err != nil {
		return false, at, err
	}
	b.mutex.Lock()
	waits = b.running.Running != ""
	b.mutex.Unlock()
	for _, request := range report.Requests {
		waits = waits || !request.Done
	}
	for _, status := range report.Statuses {
		if status.NextAt.IsZero() {
			waits = true // the first backup is due at once
		} else if at.IsZero() || status.NextAt.Before(at) {
			at = status.NextAt
		}
	}
	return waits, at, nil
}

// sendWakePacket wakes another host. The controller repeats the request until that host is connected.
func (s *session) sendWakePacket(ctx context.Context, message *pb.SendWakePacket) {
	if err := s.sendWake(ctx, wire.ToNetworkCard(message.GetNetworkCard())); err != nil {
		s.log.Error("cannot wake a host", "error", err)
	}
}

// keepWaking sends packets to a host that does not answer soon, until the context ends.
func (r *routes) keepWaking(ctx context.Context, card model.NetworkCard) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(wakeDelay):
	}
	r.log.Info("a visitor wakes a host", "network_card", net.HardwareAddr(card.Address).String())
	wake.Keep(ctx, func(ctx context.Context) {
		if err := r.sendWake(ctx, card); err != nil && ctx.Err() == nil {
			r.log.Error("cannot wake a host", "error", err)
		}
	})
}
