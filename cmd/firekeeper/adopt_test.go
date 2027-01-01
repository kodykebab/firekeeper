package main

import (
	"slices"
	"testing"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestAdoptionSelection(t *testing.T) {
	web := &pb.Discovered{Id: "web", TakeoverVersion: "web-1", ProjectVersion: "first", CanAdminister: true}
	db := &pb.Discovered{Id: "db", TakeoverVersion: "db-1", ProjectVersion: "first", CanAdminister: true}
	other := &pb.Discovered{Id: "other", TakeoverVersion: "other-1", ProjectVersion: "second", CanAdminister: true}
	all := []*pb.Discovered{web, other, db}
	group, version, err := adoptionSelection(all, "db", true)
	if err != nil || version != "first" || !slices.Equal(group, []*pb.Discovered{web, db}) {
		t.Fatalf("whole project: %v %s %v", group, version, err)
	}
	web.ProjectVersion, web.ProjectProblem = "", "missing db"
	if _, _, err := adoptionSelection(all, "web", true); err == nil {
		t.Fatal("accepted a partial project")
	}
	one, version, err := adoptionSelection(all, "web", false)
	if err != nil || version != "web-1" || !slices.Equal(one, []*pb.Discovered{web}) {
		t.Fatalf("individual: %v %s %v", one, version, err)
	}
	web.CanAdminister = false
	if _, _, err := adoptionSelection(all, "web", false); err == nil {
		t.Fatal("offered viewer management")
	}
}
