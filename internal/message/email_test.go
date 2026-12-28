package message

import (
	"bufio"
	"crypto/tls"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/model"
)

// mailServer takes one message and returns every line that it got.
func mailServer(t *testing.T, listener net.Listener, extension string) <-chan []string {
	lines := make(chan []string, 1)
	go func() {
		var got []string
		defer func() { lines <- got }()
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		defer connection.Close()
		fmt.Fprint(connection, "220 ready\r\n")
		input, inMessage := bufio.NewScanner(connection), false
		for input.Scan() {
			line := input.Text()
			got = append(got, line)
			answer := "250 ok"
			switch verb, _, _ := strings.Cut(line, " "); {
			case inMessage && line != ".":
				continue
			case inMessage:
				inMessage = false
			case verb == "EHLO":
				answer = "250-hello\r\n250 " + extension
			case verb == "AUTH":
				answer = "235 welcome"
			case verb == "STARTTLS":
				answer = "220 go"
			case verb == "DATA":
				answer, inMessage = "354 go", true
			}
			fmt.Fprint(connection, answer+"\r\n")
		}
	}()
	return lines
}

func listen(t *testing.T) net.Listener {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func TestSendEmail(t *testing.T) {
	listener := listen(t)
	lines := mailServer(t, listener, "AUTH PLAIN")
	channel := Channel{Kind: Email, URL: "smtp://" + listener.Addr().String(), Sender: "home@example.com", Recipient: "me@example.com", Token: "password"}
	message := model.Message{ID: "m-1", Title: "Café is unhealthy", Text: "Café is unhealthy.\n.\nRun `fk status` for the details."}
	if err := channel.Send(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(<-lines, "\r\n")
	for _, want := range []string{"AUTH PLAIN ", "MAIL FROM:<home@example.com>", "RCPT TO:<me@example.com>"} {
		if !strings.Contains(got, want) {
			t.Errorf("the server did not get %s in %s", want, got)
		}
	}
	_, content, _ := strings.Cut(got, "DATA\r\n")
	received, err := mail.ReadMessage(strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(quotedprintable.NewReader(received.Body))
	if err != nil || !strings.HasPrefix(string(text), "Café is unhealthy.\r\n..\r\nRun `fk status`") {
		t.Errorf("the text is %q, %v", text, err)
	}
	if received.Header.Get("Message-ID") != "<m-1@example.com>" || received.Header.Get("Subject") != "=?utf-8?q?Caf=C3=A9_is_unhealthy?=" {
		t.Errorf("the headers are %v", received.Header)
	}
}

func TestEmailNeedsAKnownServer(t *testing.T) {
	stranger := httptest.NewTLSServer(nil)
	defer stranger.Close()
	message := model.Message{ID: "m-1", Title: "Firekeeper", Text: "Hello"}
	channel := Channel{Kind: Email, Sender: "home@example.com", Recipient: "me@example.com", Token: "password"}

	encrypted := tls.NewListener(listen(t), stranger.TLS)
	channel.URL = "smtps://" + encrypted.Addr().String()
	lines := mailServer(t, encrypted, "AUTH PLAIN")
	if err := channel.Send(t.Context(), message); err == nil || len(<-lines) != 0 {
		t.Errorf("a stranger got the message: %v", err)
	}

	plain := listen(t)
	channel.URL = "smtp://" + plain.Addr().String()
	lines = mailServer(t, plain, "STARTTLS")
	err := channel.Send(t.Context(), message)
	if got := strings.Join(<-lines, "\n"); err == nil || strings.Contains(got, "AUTH") || strings.Contains(got, "MAIL") {
		t.Errorf("a stranger got %q: %v", got, err)
	}
}
