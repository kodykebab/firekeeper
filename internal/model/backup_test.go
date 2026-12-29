package model

import "testing"

func TestPlanWithoutARestore(t *testing.T) {
	shared, own := Volume{Name: "photos", Directory: "/srv/photos"}, Volume{Name: "data", Directory: "/srv/data"}
	other := Volume{Name: "photos", Existing: "photos"}
	plan := BackupPlan{
		Stacks:   []StackBackup{{Stack: "restored"}, {Stack: "gallery", Volumes: []Volume{{Name: "pictures", Directory: "/srv/photos"}}}, {Stack: "free", Volumes: []Volume{own, other}}},
		Requests: []BackupRequest{{ID: "1", Stack: "restored"}, {ID: "2", Stack: "gallery"}, {ID: "3", Stack: "free"}, {ID: "4", Stack: "removed", Volumes: []Volume{shared}}},
	}
	left := plan.Without(BackupRequest{Stack: "restored", Volumes: []Volume{shared}})
	if len(left.Stacks) != 1 || left.Stacks[0].Stack != "free" || len(left.Requests) != 1 || left.Requests[0].Stack != "free" {
		t.Errorf("left: %+v", left)
	}
	if len(plan.Stacks) != 3 || len(plan.Requests) != 4 || plan.Stacks[0].Stack != "restored" {
		t.Error("the plan itself changed")
	}
}
