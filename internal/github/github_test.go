package github

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestLimitIsNoRefusal has the answers of GitHub with the status 403. Only a refusal stops a preview.
func TestLimitIsNoRefusal(t *testing.T) {
	message := ""
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(writer, `{"message": %q}`, message)
	}))
	defer server.Close()
	for text, refused := range map[string]bool{
		"You have exceeded a secondary rate limit. Please wait a few minutes before you try again.": false,
		"Resource not accessible by personal access token":                                          true,
	} {
		message = text
		_, err := Account{URL: server.URL}.PullRequest(t.Context(), "me/shop", 1)
		if _, found := errors.AsType[Refusal](err); found != refused || err == nil {
			t.Errorf("%q gives %v", text, err)
		}
	}
}

func TestPullRequestsPastForks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("base") != "main" || query.Get("state") != "open" {
			http.Error(w, "wrong selection", 400)
			return
		}
		item := func(number int, repo, sha string) any {
			return map[string]any{"number": number, "state": "open", "head": map[string]any{"sha": sha, "repo": map[string]string{"full_name": repo}}}
		}
		sha := strings.Repeat("a", 40)
		switch query.Get("page") {
		case "1":
			var forks []any
			for i := range 100 {
				forks = append(forks, item(i+10, "fork/shop", sha))
			}
			json.NewEncoder(w).Encode(forks)
		case "2":
			json.NewEncoder(w).Encode([]any{item(4, "", ""), item(3, "owner/shop", "main"), item(2, "owner/shop", sha)})
		default:
			http.Error(w, "unexpected page", 400)
		}
	}))
	defer server.Close()
	requests, err := Account{URL: server.URL}.PullRequests(t.Context(), "owner/shop", "main")
	if err != nil || len(requests) != 1 || requests[0].Number != 2 {
		t.Fatalf("requests: %v, %v", requests, err)
	}
}
