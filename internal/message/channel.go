// Package message sends messages to the services that the user chose.
package message

import (
	"context"
	"errors"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

const sendTimeout = 10 * time.Second

// Kind is the service behind a channel.
type Kind string

const (
	Ntfy     Kind = "NTFY"
	Webhook  Kind = "WEBHOOK"
	Gotify   Kind = "GOTIFY"
	Discord  Kind = "DISCORD"
	Telegram Kind = "TELEGRAM"
	Email    Kind = "EMAIL"
)

// TelegramServer is the URL of every channel to Telegram.
const TelegramServer = "https://api.telegram.org"

// Channel is a place for messages. Its URL is a secret too, because it often is all that a sender needs.
type Channel struct {
	Kind Kind   `json:"kind"`
	URL  string `json:"url"`
	// Token is the password for email.
	Token string `json:"token,omitempty"`
	// Recipient is a chat of Telegram or an email address.
	Recipient string `json:"recipient,omitempty"`
	Sender    string `json:"sender,omitempty"`
	User      string `json:"user,omitempty"`
}

// SameDestination compares recipients, including the app identified by a Gotify token.
func (c Channel) SameDestination(other Channel) bool {
	return c.Kind == other.Kind && c.URL == other.URL && c.Recipient == other.Recipient && (c.Kind != Gotify || c.Token == other.Token)
}

// Check returns what is wrong with the settings.
func (c Channel) Check() error {
	if c.Kind == Email {
		return c.checkEmail()
	}
	address, err := url.Parse(c.URL)
	switch {
	case err != nil || address.Scheme != "https" && address.Scheme != "http" || address.Host == "" || len(c.URL) > 2048:
		return errors.New("the URL must start with https:// or http:// and name a host")
	case strings.ContainsFunc(c.Token, func(letter rune) bool { return letter <= ' ' || letter > '~' }):
		return errors.New("the token has a character that no token has")
	case c.Sender != "" || c.User != "":
		return errors.New("only email has a sender and a user")
	case c.Recipient != "" && c.Kind != Telegram:
		return errors.New("only email and Telegram have a recipient")
	}
	switch c.Kind {
	case Webhook:
	case Ntfy:
		if strings.Trim(address.Path, "/") == "" {
			return errors.New("the URL needs a topic, such as https://ntfy.example.com/my-topic")
		}
	case Gotify:
		if c.Token == "" {
			return errors.New("Gotify needs the token of an app")
		}
	case Discord:
		if !strings.Contains(address.Path, "/webhooks/") || c.Token != "" {
			return errors.New("Discord needs only the URL of a webhook, such as https://discord.com/api/webhooks/…")
		}
	case Telegram:
		if c.Token == "" || strings.Contains(c.Token, "/") || c.Recipient == "" {
			return errors.New("Telegram needs the token of a bot and the ID of a chat")
		}
	default:
		return errors.New("the channel has an unknown kind")
	}
	return nil
}

func (c Channel) checkEmail() error {
	address, err := url.Parse(c.URL)
	switch {
	case err != nil || address.Scheme != "smtps" && address.Scheme != "smtp" || address.Hostname() == "" || address.User != nil || strings.Trim(address.Path, "/") != "":
		return errors.New("the mail server must look like smtps://smtp.example.com or smtp://smtp.example.com:587")
	case !isAddress(c.Sender) || !isAddress(c.Recipient):
		return errors.New("the sender and the recipient must be email addresses")
	case c.User != "" && c.Token == "":
		return errors.New("the user needs a password")
	}
	return nil
}

func isAddress(text string) bool {
	address, err := mail.ParseAddress(text)
	return err == nil && address.Address == text
}

// Host returns the part of the URL that is not a secret.
func (c Channel) Host() string {
	address, err := url.Parse(c.URL)
	if err != nil {
		return ""
	}
	return address.Host
}

// Send delivers a message once. The error never contains the URL or the token.
func (c Channel) Send(ctx context.Context, message model.Message) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if c.Kind == Email {
		return c.sendEmail(ctx, message)
	}
	return c.post(ctx, message)
}
