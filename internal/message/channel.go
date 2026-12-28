// Package message sends messages to the services that the user chose.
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
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

const sendTimeout = 10 * time.Second

// Kind is the service behind a channel.
type Kind string

const (
	Ntfy    Kind = "NTFY"
	Webhook Kind = "WEBHOOK"
)

// Channel is a place for messages. Its URL is a secret too, because it often is all that a sender needs.
type Channel struct {
	Kind  Kind   `json:"kind"`
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
}

// A redirect could carry the token to another host.
var client = &http.Client{Timeout: sendTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Check returns what is wrong with the settings.
func (c Channel) Check() error {
	address, err := url.Parse(c.URL)
	switch {
	case err != nil || address.Scheme != "https" && address.Scheme != "http" || address.Host == "" || len(c.URL) > 2048:
		return errors.New("the URL must start with https:// or http:// and name a host")
	case c.Kind == Ntfy && strings.Trim(address.Path, "/") == "":
		return errors.New("the URL needs a topic, such as https://ntfy.example.com/my-topic")
	case strings.ContainsFunc(c.Token, func(letter rune) bool { return letter <= ' ' || letter > '~' }):
		return errors.New("the token has a character that no token has")
	}
	return nil
}

// Host returns the part of the URL that is not a secret.
func (c Channel) Host() string {
	address, err := url.Parse(c.URL)
	if err != nil {
		return ""
	}
	return address.Host
}

// Send delivers a message once. The error never contains the URL.
func (c Channel) Send(ctx context.Context, message model.Message) error {
	content, contentType := []byte(message.Text), "text/plain; charset=utf-8"
	if c.Kind == Webhook {
		encoded, err := json.Marshal(message)
		if err != nil {
			return err
		}
		content, contentType = encoded, "application/json"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(content))
	if err != nil {
		return errors.New("the URL is not valid")
	}
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("User-Agent", "firekeeper")
	if c.Kind == Ntfy {
		request.Header.Set("Title", message.Title)
		if len(message.Problems) > 0 {
			request.Header.Set("Priority", "high")
		}
	}
	if c.Token != "" {
		request.Header.Set("Authorization", "Bearer "+c.Token)
	}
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
