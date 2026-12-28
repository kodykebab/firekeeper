package wire

import (
	"reflect"
	"testing"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

func TestStatusSurvivesTheTrip(t *testing.T) {
	for _, state := range []model.ObservedState{
		model.ObservedUnknown, model.ObservedMissing, model.ObservedCreated, model.ObservedStopped, model.ObservedRunning,
		model.ObservedPaused, model.ObservedStopping, model.ObservedCrashed, model.ObservedOther,
	} {
		for _, health := range []model.Health{model.HealthUnknown, model.HealthHealthy, model.HealthUnhealthy} {
			want := model.WorkloadStatus{
				WorkloadID: "w", AcceptedGeneration: 3, ObservedGeneration: 2, Converged: true, State: state, Health: health,
				Action: "WAIT", Blocked: true, Reason: model.ReasonDependency, Detail: "d", Operation: "o",
				Task:     &model.TaskStatus{NextAt: time.Unix(9, 0).UTC(), MissedAt: time.Unix(6, 0).UTC(), Last: model.TaskRun{WantedAt: time.Unix(7, 0).UTC(), FinishedAt: time.Unix(8, 0).UTC(), Problem: "p"}},
				Instance: model.Instance{RuntimeID: "r", WorkloadID: "w", Generation: 2, State: state, RawState: "raw", ExitCode: 137, StartedAt: time.Unix(5, 0).UTC(), ImageDigest: "i", Secrets: map[string]uint64{"key": 2}},
			}
			if got := ToStatus(FromStatus(want)); !reflect.DeepEqual(got, want) {
				t.Errorf("got  %+v\nwant %+v", got, want)
			}
		}
	}
}

func TestUnknownStateIsNeverAFact(t *testing.T) {
	got := ToStatus(&pb.WorkloadStatus{WorkloadId: "w", ObservedGeneration: 4, Converged: true, State: 99})
	if got.State != model.ObservedUnknown || got.Converged || got.ObservedGeneration != 0 {
		t.Errorf("got %+v", got)
	}
}

func TestDiscoveredSurvivesTheTrip(t *testing.T) {
	want := model.Discovered{
		Key: model.DiscoveryKey("/run/docker.sock", "db"), Kind: model.DiscoveredVM, Runtime: "/run/docker.sock", Name: "db", State: model.ObservedOther, RawState: "dead",
		StartedAt: time.Unix(5, 0).UTC(), Image: "i", ComposeProject: "c", VagrantDirectory: "v", Ports: []string{"p"}, Mounts: []string{"m"}, Networks: []string{"n"},
		RestartPolicy: "always", EnvironmentNames: []string{"E"}, MemoryLimitBytes: 9, RuntimeID: "r", TakeoverProblem: "t",
	}
	if got := ToDiscovered(FromDiscovered(want)); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}
