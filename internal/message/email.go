package message

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/url"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

func (c Channel) sendEmail(ctx context.Context, message model.Message) error {
	content, err := c.email(message)
	if err != nil {
		return err
	}
	connection, err := c.connect(ctx)
	if err != nil {
		return fmt.Errorf("%s does not answer: %w", c.Host(), err)
	}
	defer connection.Close()
	defer context.AfterFunc(ctx, func() { connection.Close() })()
	if err := c.deliver(connection, content); err != nil {
		return fmt.Errorf("%s did not take the message: %w", c.Host(), cmp.Or(ctx.Err(), err))
	}
	return nil
}

// connect uses TLS from the start for smtps.
func (c Channel) connect(ctx context.Context) (net.Conn, error) {
	server, err := url.Parse(c.URL)
	if err != nil {
		return nil, err
	}
	if server.Scheme == "smtps" {
		return (&tls.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(server.Hostname(), cmp.Or(server.Port(), "465")))
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(server.Hostname(), cmp.Or(server.Port(), "587")))
}

func (c Channel) deliver(connection net.Conn, content []byte) error {
	server, err := url.Parse(c.URL)
	if err != nil {
		return err
	}
	session, err := smtp.NewClient(connection, server.Hostname())
	if err != nil {
		return err
	}
	defer session.Close()
	if offered, _ := session.Extension("STARTTLS"); offered && server.Scheme == "smtp" {
		if err := session.StartTLS(&tls.Config{ServerName: server.Hostname()}); err != nil {
			return err
		}
	}
	if c.Token != "" {
		// PlainAuth never sends the password over a connection without TLS.
		if err := session.Auth(smtp.PlainAuth("", cmp.Or(c.User, c.Sender), c.Token, server.Hostname())); err != nil {
			return err
		}
	}
	if err := session.Mail(c.Sender); err != nil {
		return err
	}
	if err := session.Rcpt(c.Recipient); err != nil {
		return err
	}
	body, err := session.Data()
	if err != nil {
		return err
	}
	if _, err := body.Write(content); err != nil {
		return err
	}
	if err := body.Close(); err != nil {
		return err
	}
	session.Quit() // the server has the message already
	return nil
}

func (c Channel) email(message model.Message) ([]byte, error) {
	var content bytes.Buffer
	_, domain, _ := strings.Cut(c.Sender, "@")
	for _, header := range [][2]string{
		{"From", "Firekeeper <" + c.Sender + ">"},
		{"To", "<" + c.Recipient + ">"},
		{"Subject", mime.QEncoding.Encode("utf-8", message.Title)},
		{"Date", time.Now().Format(time.RFC1123Z)},
		{"Message-ID", "<" + message.ID + "@" + domain + ">"},
		{"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
	} {
		content.WriteString(header[0] + ": " + header[1] + "\r\n")
	}
	content.WriteString("\r\n")
	body := quotedprintable.NewWriter(&content)
	if _, err := body.Write([]byte(message.Text + "\n")); err != nil {
		return nil, err
	}
	if err := body.Close(); err != nil {
		return nil, err
	}
	return content.Bytes(), nil
}
