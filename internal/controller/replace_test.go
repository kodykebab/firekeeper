package controller

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

func TestLostNode(t *testing.T) {
	for name, test := range map[string]struct {
		act  func(*fleet, *session)
		lost bool
	}{
		"silent for 5 minutes": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), 0, nil, nil, nil)
			f.close(s)
			time.Sleep(defaultReplaceDelay + time.Second)
		}, true},
		"a reboot": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), 0, nil, nil, nil)
			f.close(s)
			time.Sleep(defaultReplaceDelay - time.Second)
		}, false},
		"back without a report": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), 0, nil, nil, nil)
			f.close(s)
			time.Sleep(defaultReplaceDelay + time.Second)
			open(t, f, "p")
		}, false},
		"asleep": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), 0, nil, nil, nil)
			f.announceSleep(s)
			f.close(s)
			time.Sleep(time.Hour)
		}, false},
		"asleep, and nobody can wake it": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), 0, nil, nil, nil)
			f.announceSleep(s)
			f.close(s)
			time.Sleep(time.Hour)
			f.giveUpWaking("n")
		}, true},
		"in maintenance": {func(f *fleet, s *session) {
			f.report(s, f.challenge(s), 0, nil, []string{string(model.ReasonMaintenance)}, nil)
			f.close(s)
			time.Sleep(time.Hour)
		}, false},
		"never seen since the controller started": {func(f *fleet, s *session) {
			f.close(s)
			time.Sleep(defaultReplaceDelay + time.Second)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &Controller{fleet: newFleet()}
				r := &replacer{Controller: c, startedAt: time.Now()}
				test.act(c.fleet, open(t, c.fleet, "p"))
				if lost := r.isLost(store.Node{ID: "n", Approved: true}); lost != test.lost {
					t.Errorf("lost is %v", lost)
				}
			})
		})
	}
}
