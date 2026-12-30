package github

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Checks returns the first unmet requirement. Only an explicit success for this SHA counts.
func (a Account) Checks(ctx context.Context, repository, commit string, required *model.GitHubChecks) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if len(required.Workflows) > 0 {
		runs, err := a.workflowRuns(ctx, repository, commit)
		if err != nil {
			return "", err
		}
		for _, name := range required.Workflows {
			run := runs[name]
			if run.Status != "completed" || run.Conclusion != "success" {
				state := cmp.Or(run.Status, "missing")
				if state == "completed" {
					state = cmp.Or(run.Conclusion, "unknown")
				}
				return fmt.Sprintf("workflow %s (%s)", name, state), nil
			}
		}
	}
	if len(required.Statuses) > 0 {
		statuses, err := a.latestStatuses(ctx, repository, commit, required.Statuses)
		if err != nil {
			return "", err
		}
		for _, name := range required.Statuses {
			if state := statuses[strings.ToLower(name)]; state != "success" {
				return fmt.Sprintf("status %s (%s)", name, cmp.Or(state, "missing")), nil
			}
		}
	}
	return "", nil
}

type workflowRun struct {
	Path, Status, Conclusion string
	Head                     string `json:"head_sha"`
	Number                   int64  `json:"run_number"`
	Attempt                  int64  `json:"run_attempt"`
}

// workflowRuns selects the newest run of each file, including a rerun still in progress.
func (a Account) workflowRuns(ctx context.Context, repository, commit string) (map[string]workflowRun, error) {
	latest := map[string]workflowRun{}
	for page := 1; ; page++ {
		var answer struct {
			Count int           `json:"total_count"`
			Runs  []workflowRun `json:"workflow_runs"`
		}
		path := "/repos/" + repository + "/actions/runs?head_sha=" + commit + "&exclude_pull_requests=true&per_page=100&page=" + strconv.Itoa(page)
		if err := a.readChecks(ctx, path, "Actions", &answer); err != nil {
			return nil, err
		}
		// GitHub limits searches by head SHA to 1,000 results.
		if answer.Count > 1000 {
			return nil, errors.New("too many GitHub workflow runs to verify this commit")
		}
		if len(answer.Runs) != min(100, answer.Count-(page-1)*100) {
			return nil, errors.New("GitHub returned an incomplete list of workflow runs")
		}
		for _, run := range answer.Runs {
			file, _, _ := strings.Cut(run.Path, "@")
			name, ok := strings.CutPrefix(file, ".github/workflows/")
			if !ok || run.Head != commit {
				continue
			}
			before, known := latest[name]
			if !known || run.Number > before.Number || run.Number == before.Number && run.Attempt > before.Attempt {
				latest[name] = run
			}
		}
		if page*100 >= answer.Count {
			return latest, nil
		}
	}
}

// latestStatuses reads newest first. A Firekeeper status must never release its own deploy.
func (a Account) latestStatuses(ctx context.Context, repository, commit string, required []string) (map[string]string, error) {
	latest := map[string]string{}
	remaining := map[string]bool{}
	for _, name := range required {
		remaining[strings.ToLower(name)] = true
	}
	for page := 1; ; page++ {
		var statuses []Status
		path := "/repos/" + repository + "/commits/" + commit + "/statuses?per_page=100&page=" + strconv.Itoa(page)
		if err := a.readChecks(ctx, path, "Commit statuses", &statuses); err != nil {
			return nil, err
		}
		for _, status := range statuses {
			key := strings.ToLower(status.Context)
			if remaining[key] && !strings.HasPrefix(key, "firekeeper/") {
				latest[key] = cmp.Or(status.State, "unknown")
				delete(remaining, key)
			}
		}
		if len(remaining) == 0 || len(statuses) < 100 {
			return latest, nil
		}
	}
}

func (a Account) readChecks(ctx context.Context, path, permission string, answer any) error {
	content, err := a.read(ctx, path, "application/vnd.github+json")
	if err != nil {
		if _, refused := errors.AsType[Refusal](err); refused || errors.Is(err, statusError(http.StatusNotFound)) {
			return Refusal("GitHub cannot show the results. The token needs read access to " + permission)
		}
		return err
	}
	return json.Unmarshal(content, answer)
}
