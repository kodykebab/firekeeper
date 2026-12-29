package github

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
