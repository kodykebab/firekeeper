package main

import (
	"maps"
	"testing"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestChooseWinners(t *testing.T) {
	differences := []*pb.Difference{{WorkloadId: "1", Stack: "shop", Workload: "web"}, {WorkloadId: "2", Stack: "shop", Workload: "db"}}
	winners, err := chooseWinners(differences, []string{"agent", "shop/db=controller"})
	if want := map[string]pb.Winner{"1": pb.Winner_WINNER_AGENT, "2": pb.Winner_WINNER_CONTROLLER}; err != nil || !maps.Equal(winners, want) {
		t.Errorf("got %v and %v, want %v", winners, err, want)
	}
	// A wrong name must not give the workload to the other side.
	for _, keep := range [][]string{{"agent", "shpo/db=controller"}, {"shop/db=agent"}, {"agent", "shop/db=both"}} {
		if winners, err := chooseWinners(differences, keep); err == nil {
			t.Errorf("--keep %v gave %v", keep, winners)
		}
	}
}
