package message

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/model"
)

func TestSend(t *testing.T) {
	var got *http.Request
	var body []byte
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		got = request
		body, _ = io.ReadAll(request.Body)
		switch request.URL.Path {
		case "/moved":
			http.Redirect(writer, request, "/topic", http.StatusTemporaryRedirect)
		case "/closed":
			writer.WriteHeader(http.StatusForbidden)
		}
	}))
	defer server.Close()
	message := model.Message{ID: "m-1", Title: "notes/web is unhealthy", Text: "notes/web is unhealthy.", Problems: []model.Problem{{Name: "notes/web", Text: "is unhealthy", Stack: "notes"}}}

	if err := (Channel{Kind: Ntfy, URL: server.URL + "/topic", Token: "tk_secret"}).Send(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	if got.Header.Get("Title") != message.Title || got.Header.Get("Priority") != "high" || got.Header.Get("Authorization") != "Bearer tk_secret" || string(body) != message.Text {
		t.Errorf("ntfy got %v with %q", got.Header, body)
	}

	if err := (Channel{Kind: Webhook, URL: server.URL + "/hook"}).Send(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	var decoded model.Message
	if err := json.Unmarshal(body, &decoded); err != nil || decoded.ID != "m-1" || decoded.Problems[0].Stack != "notes" {
		t.Errorf("the webhook got %s, %v", body, err)
	}

	for path, want := range map[string]string{"/moved?key=hidden": "307", "/closed?key=hidden": "403"} {
		err := (Channel{Kind: Webhook, URL: server.URL + path}).Send(t.Context(), message)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%s: %v", path, err)
		}
	}
	address := server.URL
	server.Close()
	if err := (Channel{Kind: Webhook, URL: address + "/hook?key=hidden"}).Send(t.Context(), message); err == nil || strings.Contains(err.Error(), "hidden") {
		t.Errorf("a closed server: %v", err)
	}
}

func TestCheck(t *testing.T) {
	for _, channel := range []Channel{
		{Kind: Webhook, URL: "example.com/hook"}, {Kind: Webhook, URL: "file:///etc/passwd"}, {Kind: Webhook, URL: "https://"},
		{Kind: Ntfy, URL: "https://ntfy.example.com/"}, {Kind: Ntfy, URL: "https://ntfy.example.com/topic", Token: "two\nlines"},
	} {
		if channel.Check() == nil {
			t.Errorf("%+v is accepted", channel)
		}
	}
	if err := (Channel{Kind: Ntfy, URL: "http://nas.lan:8080/topic"}).Check(); err != nil {
		t.Error(err)
	}
}
