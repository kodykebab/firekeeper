package controller

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

func running(generation uint64) []model.WorkloadStatus {
	return []model.WorkloadStatus{{WorkloadID: "w", AcceptedGeneration: generation, ObservedGeneration: generation, State: model.ObservedRunning, Converged: true}}
}

func open(t *testing.T, f *fleet, process string) *session {
	t.Helper()
	opened, err := f.open("n", process)
	if err != nil {
		t.Fatal(err)
	}
	return opened
}

func (f *fleet) isFresh() bool {
	_, fresh, _ := f.observed("n", "w")
	return fresh
}

// TestFreshness covers acceptance test A13.
func TestFreshness(t *testing.T) {
	for name, test := range map[string]struct {
		act   func(*fleet, *session)
		fresh bool
	}{
		"prompt report": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), time.Second, running(1), nil, nil)
		}, true},
		"delayed report": {func(f *fleet, s *session) {
			value := f.challenge(s)
			time.Sleep(46 * time.Second)
			f.report(s, value, 0, running(1), nil, nil)
		}, false},
		"old sample in a prompt report": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), 46*time.Second, running(1), nil, nil)
		}, false},
		"sample from the future": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), -time.Second, running(1), nil, nil)
		}, false},
		"unknown challenge": {func(f *fleet, s *session) {
			f.challenge(s)
			f.report(s, []byte("guess"), 0, running(1), nil, nil)
		}, false},
		"challenge of an earlier session": {func(f *fleet, s *session) {
			value := f.challenge(s)
			f.report(open(t, f, "p"), value, 0, running(1), nil, nil)
		}, false},
		"replay on a replaced session": {func(f *fleet, s *session) {
			value := f.challenge(s)
			open(t, f, "p")
			f.report(s, value, 0, running(1), nil, nil)
		}, false},
		"time passes": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), 0, running(1), nil, nil)
			time.Sleep(45 * time.Second)
		}, false},
		"the session ends": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), 0, running(1), nil, nil)
			f.close(s)
		}, false},
		"the host announces sleep": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), 0, running(1), nil, nil)
			f.announceSleep(s)
		}, false},
		"the runtime stops answering": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), 0, running(1), nil, nil)
			f.report(s, f.challenge(s), 0, []model.WorkloadStatus{{WorkloadID: "w", AcceptedGeneration: 1, State: model.ObservedUnknown}}, nil, nil)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFleet()
				s := open(t, f, "p")
				test.act(f, s)
				if got := f.isFresh(); got != test.fresh {
					t.Errorf("fresh is %v", got)
				}
			})
		})
	}
}

// TestConnectivity covers acceptance test A14.
func TestConnectivity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFleet()
		want := func(when string, connectivity pb.Connectivity) {
			t.Helper()
			if got := f.node("n").connectivity; got != connectivity {
				t.Errorf("%s: got %s, want %s", when, got, connectivity)
			}
		}
		want("before the first session", pb.Connectivity_CONNECTIVITY_UNKNOWN)
		s := open(t, f, "p")
		want("after the registration", pb.Connectivity_CONNECTIVITY_RECOVERING)
		f.report(s, f.challenge(s), 0, running(1), nil, nil)
		want("after the inventory", pb.Connectivity_CONNECTIVITY_ONLINE)
		time.Sleep(30 * time.Second)
		want("30 seconds of silence", pb.Connectivity_CONNECTIVITY_STALE)
		f.report(s, f.challenge(s), 0, running(1), nil, nil)
		f.close(s)
		want("a lost session", pb.Connectivity_CONNECTIVITY_STALE)
		time.Sleep(61 * time.Second)
		want("61 seconds of silence", pb.Connectivity_CONNECTIVITY_UNREACHABLE)
		last, fresh, _ := f.observed("n", "w")
		if fresh || last.status.State != model.ObservedRunning {
			t.Errorf("the last known state is %+v, fresh %v", last.status, fresh)
		}
	})
}

func TestSecondAgent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFleet()
		first := open(t, f, "p1")
		if _, err := f.open("n", "p2"); !errors.Is(err, errSecondAgent) {
			t.Fatalf("a second live agent connected: %v", err)
		}
		select {
		case <-first.replaced:
			t.Error("the first session ended")
		default:
		}
		time.Sleep(31 * time.Second)
		open(t, f, "p2") // the first one is silent, for example after a reboot
		<-first.replaced
		f.close(first)
		if f.node("n").connectivity != pb.Connectivity_CONNECTIVITY_RECOVERING {
			t.Error("the end of the old session closed the new one")
		}
	})
}

func TestSummaryIsNeverAGuess(t *testing.T) {
	stopped := model.Intent{Generation: 2, Desired: model.DesiredStopped}
	status := model.WorkloadStatus{AcceptedGeneration: 2, ObservedGeneration: 2, State: model.ObservedStopped, Converged: true}
	if got := summary(stopped, status, true, true); got != pb.Summary_SUMMARY_STOPPED {
		t.Errorf("a fresh stop is %s", got)
	}
	if got := summary(stopped, status, false, false); got != pb.Summary_SUMMARY_UNKNOWN {
		t.Errorf("an old stop is %s", got)
	}
	status.ObservedGeneration, status.AcceptedGeneration = 1, 1
	if got := summary(stopped, status, true, true); got != pb.Summary_SUMMARY_WORKING {
		t.Errorf("the stop of an older generation is %s", got)
	}
}
