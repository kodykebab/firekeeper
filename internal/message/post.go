package message

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/kodykebab/firekeeper/internal/model"
)

// The services refuse a longer text.
const (
	discordLetters  = 2000
	telegramLetters = 4096
)

// A redirect could carry the token to another host.
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (c Channel) post(ctx context.Context, message model.Message) error {
	request, err := c.request(ctx, message)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", "firekeeper")
	response, err := client.Do(request)
	if err != nil {
		var failed *url.Error
		if errors.As(err, &failed) {
			err = failed.Err
		}
		return fmt.Errorf("%s does not answer: %w", c.Host(), err)
	}
	defer response.Body.Close()
	io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10)) // the connection can then be used again
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("%s refused the message: %s", c.Host(), response.Status)
	}
	return nil
}

func (c Channel) request(ctx context.Context, message model.Message) (*http.Request, error) {
	switch c.Kind {
	case Ntfy:
		return c.ntfyRequest(ctx, message)
	case Gotify:
		// From 8 on, a phone also vibrates.
		priority := 5
		if len(message.Problems) > 0 {
			priority = 8
		}
		request, err := jsonRequest(ctx, strings.TrimSuffix(c.URL, "/")+"/message", map[string]any{"title": message.Title, "message": message.Text, "priority": priority})
		if err == nil {
			request.Header.Set("X-Gotify-Key", c.Token)
		}
		return request, err
	case Discord:
		// The name of an app must not call people.
		return jsonRequest(ctx, c.URL, map[string]any{"content": shorten(message.Text, discordLetters), "allowed_mentions": map[string]any{"parse": []string{}}})
	case Telegram:
		return jsonRequest(ctx, strings.TrimSuffix(c.URL, "/")+"/bot"+c.Token+"/sendMessage", map[string]any{"chat_id": c.Recipient, "text": shorten(message.Text, telegramLetters)})
	default:
		request, err := jsonRequest(ctx, c.URL, message)
		if err == nil && c.Token != "" {
			request.Header.Set("Authorization", "Bearer "+c.Token)
		}
		return request, err
	}
}

func (c Channel) ntfyRequest(ctx context.Context, message model.Message) (*http.Request, error) {
	request, err := newRequest(ctx, c.URL, "text/plain; charset=utf-8", []byte(message.Text))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Title", message.Title)
	if len(message.Problems) > 0 {
		request.Header.Set("Priority", "high")
	}
	if c.Token != "" {
		request.Header.Set("Authorization", "Bearer "+c.Token)
	}
	return request, nil
}

func jsonRequest(ctx context.Context, address string, content any) (*http.Request, error) {
	encoded, err := json.Marshal(content)
	if err != nil {
		return nil, err
	}
	return newRequest(ctx, address, "application/json", encoded)
}

func newRequest(ctx context.Context, address, contentType string, content []byte) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(content))
	if err != nil {
		return nil, errors.New("the URL is not valid") // the full error contains the URL
	}
	request.Header.Set("Content-Type", contentType)
	return request, nil
}

func shorten(text string, letters int) string {
	if all := []rune(text); len(all) > letters {
		return string(all[:letters-1]) + "…"
	}
	return text
}
