package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"golang.org/x/net/websocket"

	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

const (
	// terminalProtocol is what the browser asks for. The token follows as a second protocol, because a browser cannot
	// add a header to a WebSocket.
	terminalProtocol = "firekeeper-terminal"
	maximumInput     = 64 << 10
)

// terminalEnd is the last message to the browser.
type terminalEnd struct {
	ExitCode int    `json:"exitCode"`
	Error    string `json:"error,omitempty"`
}

// serveTerminal connects a terminal in the browser to a shell. Binary messages carry its input and output. A text message
// from the browser is a new size.
func (s *uiServer) serveTerminal(writer http.ResponseWriter, request *http.Request, workloadID string) {
	server := websocket.Server{
		Handshake: func(configuration *websocket.Config, _ *http.Request) error {
			given := configuration.Protocol
			if len(given) != 2 || given[0] != terminalProtocol || subtle.ConstantTimeCompare([]byte(given[1]), []byte(s.token)) != 1 {
				return errors.New("the session ended")
			}
			configuration.Protocol = slices.Clone(given[:1])
			return nil
		},
		Handler: func(browser *websocket.Conn) {
			browser.MaxPayloadBytes = maximumInput
			var end terminalEnd
			exitCode, err := s.runTerminal(browser, workloadID)
			if end.ExitCode = exitCode; err != nil {
				end.Error = message(err)
			}
			websocket.JSON.Send(browser, end)
		},
	}
	server.ServeHTTP(writer, request)
}

func (s *uiServer) runTerminal(browser *websocket.Conn, workloadID string) (exitCode int, err error) {
	ctx, cancel := context.WithCancel(browser.Request().Context())
	defer cancel()
	shell, err := s.openShell(ctx, workloadID, true, nil)
	if err != nil {
		return 0, err
	}
	defer shell.Close()
	go func() {
		defer shell.Close() // the browser is gone
		for terminalInput.Receive(browser, shell) == nil {
		}
	}()
	browser.PayloadType = websocket.BinaryFrame
	return shell.Output(browser, io.Discard)
}

// terminalInput passes one message of the browser to a shell.
var terminalInput = websocket.Codec{Unmarshal: func(content []byte, kind byte, to any) error {
	shell := to.(*tunnel.Shell)
	if kind == websocket.BinaryFrame {
		_, err := shell.Write(content)
		return err
	}
	var size runtime.TerminalSize
	if err := json.Unmarshal(content, &size); err != nil {
		return err
	}
	return shell.Resize(size)
}}
