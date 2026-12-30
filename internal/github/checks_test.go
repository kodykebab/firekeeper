package github

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/model"
)

func TestChecks(t *testing.T) {
	sha := strings.Repeat("a", 40)
	run := workflowRun{Path: ".github/workflows/ci.yml@main", Head: sha, Number: 4, Attempt: 1, Status: "completed", Conclusion: "success"}
	repeat, older, wrong := run, run, run
	repeat.Attempt, repeat.Status = 2, "in_progress"
	older.Number, older.Attempt, older.Conclusion = 3, 5, "failure"
	wrong.Number, wrong.Head = 5, strings.Repeat("b", 40)
	for _, test := range []struct {
		name     string
		runs     []workflowRun
		statuses []Status
		want     string
	}{
		{"wrong commit", []workflowRun{wrong}, nil, "missing"},
		{"repeat", []workflowRun{repeat, run, wrong}, nil, "in_progress"},
		{"older success", []workflowRun{older, run}, []Status{{Context: "Lint", State: "failure"}, {Context: "lint", State: "success"}}, "failure"},
		{"only our own status", []workflowRun{run}, []Status{{Context: "Firekeeper/shop/web", State: "success"}}, "missing"},
		{"passed", []workflowRun{run, older}, []Status{{Context: "LINT", State: "success"}, {Context: "lint", State: "pending"}}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				switch r.URL.Path {
				case "/repos/me/shop/actions/runs":
					if q.Get("head_sha") != sha {
						t.Error("wrong head")
					}
					json.NewEncoder(w).Encode(map[string]any{"total_count": len(test.runs), "workflow_runs": test.runs})
				case "/repos/me/shop/commits/" + sha + "/statuses":
					if q.Get("page") == "1" {
						json.NewEncoder(w).Encode(make([]Status, 100))
						return
					}
					json.NewEncoder(w).Encode(test.statuses)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			missing, err := (Account{URL: server.URL}).Checks(t.Context(), "me/shop", sha, &model.GitHubChecks{Workflows: []string{"ci.yml"}, Statuses: []string{"lint"}})
			if err != nil || !strings.Contains(missing, test.want) || test.want == "" && missing != "" {
				t.Fatalf("missing %q, error %v", missing, err)
			}
		})
	}
}

func TestIncompleteWorkflowList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"total_count": 2, "workflow_runs": []workflowRun{{Path: ".github/workflows/ci.yml", Head: "abc", Status: "completed", Conclusion: "success"}}})
	}))
	defer server.Close()
	if _, err := (Account{URL: server.URL}).Checks(t.Context(), "me/shop", "abc", &model.GitHubChecks{Workflows: []string{"ci.yml"}}); err == nil {
		t.Fatal("accepted an incomplete response")
	}
}

func TestStatusPermission(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	_, err := (Account{URL: server.URL, Token: "secret"}).Checks(t.Context(), "me/shop", "abc", &model.GitHubChecks{Statuses: []string{"lint"}})
	if err == nil || !strings.Contains(err.Error(), "read access to Commit statuses") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unexpected permission error: %v", err)
	}
}
