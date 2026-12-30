package controller

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// TestNextProblem follows one workload. Each letter is its condition after another minute, and the delay is two minutes.
func TestNextProblem(t *testing.T) {
	conditions := map[rune]condition{'b': conditionBad, 'g': conditionGood, '?': conditionUnknown}
	for conditionsOverTime, want := range map[string]string{
		"gbg":         "",             // a short failure
		"gbbbbbb":     "problem at 3", // one message only
		"bbbggg":      "problem at 2, solved at 5",
		"bbbgbbbbgbb": "problem at 2", // the solution did not last
		"b?????b":     "problem at 6", // no message while nothing is known
		"bbb???gg":    "problem at 2", // the solution is too fresh
		"bbb???ggg":   "problem at 2, solved at 8",
		"bbbg?g":      "problem at 2, solved at 5",
	} {
		c := &Controller{}
		start := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
		var saved store.Problem
		var got []string
		exists := false
		for minute, letter := range conditionsOverTime {
			next, keep := c.nextProblem(saved, exists, finding{condition: conditions[letter], problem: model.Problem{Name: "notes/web"}}, start.Add(time.Duration(minute)*time.Minute))
			switch {
			case keep && next.Reported && !saved.Reported:
				got = append(got, "problem at "+string(rune('0'+minute)))
			case !keep && saved.Reported:
				got = append(got, "solved at "+string(rune('0'+minute)))
			}
			if saved, exists = next, keep; !keep {
				saved = store.Problem{}
			}
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("%s: %v, want %s", conditionsOverTime, got, want)
		}
	}
}

func TestWorkloadFinding(t *testing.T) {
	view := func(summary pb.Summary, reason model.Reason) *pb.Workload {
		return &pb.Workload{Stack: "notes", Name: "web", Fresh: true, Summary: summary, Status: &pb.WorkloadStatus{Reason: string(reason)}}
	}
	for _, test := range []struct {
		view *pb.Workload
		want condition
	}{
		{view(pb.Summary_SUMMARY_BLOCKED, model.ReasonCrashLoop), conditionBad},
		{view(pb.Summary_SUMMARY_BLOCKED, model.ReasonNotDeployed), conditionUnknown},
		{view(pb.Summary_SUMMARY_BLOCKED, model.ReasonRecoveryHold), conditionUnknown},
		{view(pb.Summary_SUMMARY_UNHEALTHY, ""), conditionBad},
		{view(pb.Summary_SUMMARY_WAITING, model.ReasonVolumeNotReady), conditionBad},
		{view(pb.Summary_SUMMARY_WAITING, model.ReasonImageUnavailable), conditionBad},
		{view(pb.Summary_SUMMARY_WAITING, model.ReasonDependency), conditionUnknown},
		{view(pb.Summary_SUMMARY_WORKING, model.ReasonRetryLater), conditionUnknown},
		{view(pb.Summary_SUMMARY_UNKNOWN, ""), conditionUnknown},
		{view(pb.Summary_SUMMARY_ASLEEP, ""), conditionGood},
	} {
		if got := workloadFinding(test.view); got.condition != test.want || got.condition == conditionBad && got.problem.Text == "" {
			t.Errorf("%v: %+v", test.view, got)
		}
	}
}

func TestCallFinding(t *testing.T) {
	next := timestamppb.Now()
	for _, test := range []struct {
		what  string
		fresh bool
		call  *pb.CallStatus
		want  condition
	}{
		{"before the first call", true, &pb.CallStatus{NextAt: next}, conditionGood},
		{"a failure", true, &pb.CallStatus{NextAt: next, Last: &pb.TaskRun{Problem: "it answered with status 500"}}, conditionBad},
		{"a failure and a stop", true, &pb.CallStatus{Last: &pb.TaskRun{Problem: "it answered with status 500"}}, conditionUnknown},
		{"an old report", false, &pb.CallStatus{NextAt: next, Last: &pb.TaskRun{Problem: "it answered with status 500"}}, conditionUnknown},
	} {
		found := callFindings(&pb.Workload{Fresh: test.fresh, Status: &pb.WorkloadStatus{Calls: []*pb.CallStatus{test.call}}})
		if len(found) != 1 || found[0].condition != test.want {
			t.Errorf("%s: %+v", test.what, found)
		}
	}
}

func TestDescribe(t *testing.T) {
	var many model.Message
	for range 30 {
		many.Problems = append(many.Problems, model.Problem{Name: strings.Repeat("s", 32) + "/" + strings.Repeat("w", 32), Text: "has the problem OPERATION_UNKNOWN"})
	}
	if title, text := describe(many); title != "30 problems" || len(text) > 4096 || !strings.Contains(text, "And 10 more.") {
		t.Errorf("%s: %d bytes, %s", title, len(text), text)
	}
	title, text := describe(model.Message{Solved: []model.Problem{{Name: "The node arch"}}})
	if title != "The node arch works again" || !strings.HasPrefix(text, "The node arch works again.\n") {
		t.Errorf("%s: %s", title, text)
	}
}

// TestNodeFinding covers a node that never came back after the controller started, and a host that sleeps.
func TestNodeFinding(t *testing.T) {
	c := &Controller{fleet: newFleet()}
	node := store.Node{ID: "n-1", Name: "arch"}
	check := func(what string, running time.Duration, want condition) {
		t.Helper()
		if found := c.nodeFinding(node, running); found.condition != want {
			t.Errorf("%s: %+v", what, found)
		}
	}
	check("the controller just started", time.Second, conditionUnknown)
	check("the node did not come back", 2*time.Minute, conditionBad)
	c.fleet.recallSleep(node.ID, time.Now().Add(-time.Hour))
	check("the host went to sleep before", 2*time.Minute, conditionUnknown)
	c.fleet.startWaking(node.ID)
	check("somebody wakes the host", 2*time.Minute, conditionUnknown)
	c.fleet.giveUpWaking(node.ID)
	check("the host did not wake up", 2*time.Minute, conditionBad)

	live := &liveNode{lastHeartbeat: time.Now()}
	c.fleet.nodes[node.ID] = live
	check("a heartbeat", time.Hour, conditionGood)
	live.reasons = []string{string(model.ReasonStateUnwritable)}
	check("a full disk", time.Hour, conditionBad)
	live.reasons, live.lastHeartbeat = nil, time.Now().Add(-2*time.Minute)
	check("silence", time.Hour, conditionBad)
	live.reasons = []string{string(model.ReasonMaintenance)}
	check("silence during maintenance", time.Hour, conditionUnknown)
	live.reasons, live.sleepAnnounced = nil, time.Now()
	check("sleep", time.Hour, conditionUnknown)
}

func TestChannelRecipients(t *testing.T) {
	path := filepath.Join(t.TempDir(), "controller.db")
	db, err := store.Create(path, model.Authority{ID: "home", Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	write := func(action func(*store.Tx) error) {
		t.Helper()
		if err := db.Write(t.Context(), actorController, action); err != nil {
			t.Fatal(err)
		}
	}
	filters := map[string]store.ChannelFilter{
		"all":     {},
		"shop":    {Stacks: []string{"shop"}},
		"phone":   {ErrorsOnly: true, Categories: []string{"nodes", "backups"}, Stacks: []string{"shop"}},
		"storage": {Categories: []string{"storage"}},
		"none":    {Stacks: []string{"missing"}},
	}
	write(func(tx *store.Tx) error {
		for name, filter := range filters {
			if err := tx.SaveChannel(name, []byte("saved")); err != nil {
				return err
			}
			if err := tx.FilterChannel(name, filter); err != nil {
				return err
			}
		}
		return nil
	})
	c := &Controller{}
	found := []finding{
		{id: "backup", category: "backups", condition: conditionBad, problem: model.Problem{Name: "copy", Stack: "shop", Text: "failed"}},
		{id: "other", category: "workloads", condition: conditionBad, problem: model.Problem{Name: "private", Stack: "elsewhere", Text: "failed"}},
		{id: "node", category: "nodes", condition: conditionBad, problem: model.Problem{Name: "host", Text: "failed"}},
		{id: "disk", category: "storage", condition: conditionBad, warning: true, problem: model.Problem{Name: "disk", Text: "fills soon"}},
		{id: "old", category: "backups", condition: conditionBad, warning: true, problem: model.Problem{Name: "old", Stack: "shop", Text: "is late"}},
	}
	now := time.Now()
	pass := func() {
		write(func(tx *store.Tx) error { return c.routeProblems(tx, found, now) })
		now = now.Add(3 * time.Minute)
	}
	pass()
	pass()
	pass()
	check := func(want map[string]string, solved bool) {
		t.Helper()
		write(func(tx *store.Tx) error {
			waiting, err := tx.WaitingMessages()
			if err != nil {
				return err
			}
			if len(waiting) != len(want) {
				t.Errorf("got %d messages, want %d", len(waiting), len(want))
			}
			for _, m := range waiting {
				var names []string
				for _, problem := range append(m.Problems, m.Solved...) {
					names = append(names, problem.Name)
				}
				if (len(m.Solved) > 0) != solved || strings.Join(names, ",") != want[m.Channel] || m.Channel != "all" && strings.Contains(m.Title+m.Text, "private") {
					t.Errorf("wrong batch for %s: %+v", m.Channel, m.Message)
				}
				if err := tx.SaveDelivery(m, ""); err != nil {
					return err
				}
				delete(want, m.Channel)
			}
			if len(want) > 0 {
				t.Errorf("missing recipients %v", want)
			}
			return nil
		})
	}
	check(map[string]string{"all": "copy,private,host,disk,old", "shop": "copy,old", "phone": "copy,host", "storage": "disk"}, false)
	write(func(tx *store.Tx) error {
		if err := tx.FilterChannel("none", store.ChannelFilter{}); err != nil {
			return err
		}
		if err := tx.FilterChannel("phone", store.ChannelFilter{Categories: []string{"deployments"}}); err != nil {
			return err
		}
		if err := tx.RemoveChannel("shop"); err != nil {
			return err
		}
		return tx.SaveChannel("shop", []byte("replacement"))
	})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range found {
		found[i].condition = conditionGood
	}
	pass()
	pass()
	pass()
	check(map[string]string{"all": "copy,private,host,old", "phone": "copy,host"}, true)
}

func TestFindingCategories(t *testing.T) {
	task := workloadFinding(&pb.Workload{Task: &pb.Task{}, Summary: pb.Summary_SUMMARY_FAILED, Stack: "notes"})
	if !task.matches(store.ChannelFilter{Categories: []string{"tasks"}}) || task.matches(store.ChannelFilter{Categories: []string{"workloads"}}) {
		t.Fatal("task classified as an app")
	}
	disk := diskFinding(store.Node{}, diskForecast{measured: true, daysLeft: 1})
	if disk.matches(store.ChannelFilter{ErrorsOnly: true}) || disk.matches(store.ChannelFilter{Stacks: []string{"notes"}}) {
		t.Fatal("forecast reached errors or a stack")
	}
}
