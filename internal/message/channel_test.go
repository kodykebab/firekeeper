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

func TestSendToApps(t *testing.T) {
	var got *http.Request
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		got, body = request, nil
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	message := model.Message{Title: "Two problems", Text: strings.Repeat("é", 5000), Problems: []model.Problem{{Name: "notes/web"}}}
	send := func(channel Channel) {
		t.Helper()
		if err := channel.Send(t.Context(), message); err != nil {
			t.Fatal(err)
		}
	}
	letters := func(name string) int { return len([]rune(body[name].(string))) }

	send(Channel{Kind: Gotify, URL: server.URL + "/gotify/", Token: "app"})
	if got.URL.Path != "/gotify/message" || got.Header.Get("X-Gotify-Key") != "app" || body["title"] != message.Title || letters("message") != 5000 || body["priority"] != 8.0 {
		t.Errorf("Gotify got %s with %v", got.URL, got.Header)
	}
	send(Channel{Kind: Discord, URL: server.URL + "/api/webhooks/1/key"})
	if mentions, found := body["allowed_mentions"].(map[string]any); letters("content") != 2000 || !found || len(mentions["parse"].([]any)) != 0 {
		t.Errorf("Discord got %d letters with the mentions %v", letters("content"), body["allowed_mentions"])
	}
	telegram := Channel{Kind: Telegram, URL: server.URL, Token: "1:hidden", Recipient: "-100"}
	send(telegram)
	if got.URL.Path != "/bot1:hidden/sendMessage" || body["chat_id"] != "-100" || letters("text") != 4096 {
		t.Errorf("Telegram got %s for %v", got.URL, body["chat_id"])
	}
	server.Close()
	if err := telegram.Send(t.Context(), message); err == nil || strings.Contains(err.Error(), "hidden") {
		t.Errorf("a closed server: %v", err)
	}
}

func TestCheck(t *testing.T) {
	for _, channel := range []Channel{
		{Kind: Webhook, URL: "example.com/hook"}, {Kind: Webhook, URL: "file:///etc/passwd"}, {Kind: Webhook, URL: "https://"},
		{Kind: Ntfy, URL: "https://ntfy.example.com/"}, {Kind: Ntfy, URL: "https://ntfy.example.com/topic", Token: "two\nlines"},
		{Kind: "PIGEON", URL: "https://example.com"}, {Kind: Webhook, URL: "https://example.com", Recipient: "me"},
		{Kind: Gotify, URL: "https://gotify.example.com"}, {Kind: Discord, URL: "https://discord.com/channels/1/2"},
		{Kind: Telegram, URL: TelegramServer, Token: "1:a/../b", Recipient: "1"}, {Kind: Telegram, URL: TelegramServer, Token: "1:a"},
		{Kind: Email, URL: "https://smtp.example.com", Sender: "a@example.com", Recipient: "b@example.com"},
		{Kind: Email, URL: "smtps://smtp.example.com", Sender: "a@example.com", Recipient: "b@example.com\r\nBcc: c@example.com"},
		{Kind: Email, URL: "smtps://smtp.example.com", Sender: "a@example.com", Recipient: "b@example.com", User: "a"},
	} {
		if channel.Check() == nil {
			t.Errorf("%+v is accepted", channel)
		}
	}
	if err := (Channel{Kind: Ntfy, URL: "http://nas.lan:8080/topic"}).Check(); err != nil {
		t.Error(err)
	}
}
