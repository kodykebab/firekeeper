package controller

import (
	"strings"
	"testing"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestProjectReview(t *testing.T) {
	member := func(name, runtime string) *pb.Discovered {
		return &pb.Discovered{Id: name + runtime, Runtime: runtime, RuntimeId: name + runtime, Name: name, ComposeService: name, ComposeProject: "shop"}
	}
	for _, tc := range []struct {
		issue  string
		reason string
	}{
		{"complete", ""}, {"missing", "needs db"}, {"blocked", "another runtime"}, {"old", "metadata"}, {"limit", "inventory"}, {"failed", "did not answer"},
	} {
		t.Run(tc.issue, func(t *testing.T) {
			web, db, other := member("web", "first"), member("db", "first"), member("db", "second")
			web.DependsOn = []string{"db"}
			views := []*pb.Discovered{db, other, web}
			switch tc.issue {
			case "missing":
				views = views[1:]
			case "blocked":
				db.TakeoverProblem = "another runtime"
			case "old":
				db.ComposeService = ""
			case "failed":
				db.TakeoverProblem = "the runtime did not answer"
			}
			reviewTakeovers(views, tc.issue == "limit")
			if web.TakeoverVersion == "" {
				t.Fatal("individual review was lost")
			}
			if tc.reason == "" {
				if web.ProjectVersion == "" || db.ProjectVersion != web.ProjectVersion || other.ProjectVersion == web.ProjectVersion || len(reviewedContainers(views, web.ProjectVersion)) != 2 {
					t.Fatalf("wrong grouping: %v", views)
				}
			} else if web.ProjectVersion != "" || !strings.Contains(web.ProjectProblem, tc.reason) {
				t.Fatalf("project was not blocked: %v", web)
			}
		})
	}
}
