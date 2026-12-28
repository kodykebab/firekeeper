package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"golang.org/x/net/websocket"

	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

const (
	// TerminalPath is followed by the ID of a workload.
	TerminalPath = "/terminal/"
	// TerminalProtocol is what the browser asks for.
	TerminalProtocol = "firekeeper-terminal"
	maximumInput     = 64 << 10
)

// TerminalEnd is the last message to the browser.
type TerminalEnd struct {
	ExitCode int    `json:"exitCode"`
	Error    string `json:"error,omitempty"`
}

// TerminalToken returns the token of `fk ui`. A browser cannot add a header to a WebSocket, so the token follows the
// protocol as a second one.
func TerminalToken(request *http.Request) string {
	_, token, _ := strings.Cut(request.Header.Get("Sec-WebSocket-Protocol"), ",")
	return strings.TrimSpace(token)
}

// ServeTerminal connects a terminal in the browser to a shell. Binary messages carry its input and output. A text message
// from the browser is a new size. The caller checks the origin and the session.
func ServeTerminal(writer http.ResponseWriter, request *http.Request, open func(context.Context) (*tunnel.Shell, error)) {
	server := websocket.Server{
		Handshake: func(configuration *websocket.Config, _ *http.Request) error {
			if len(configuration.Protocol) == 0 || configuration.Protocol[0] != TerminalProtocol {
				return errors.New("wrong protocol")
			}
			configuration.Protocol = slices.Clone(configuration.Protocol[:1])
			return nil
		},
		Handler: func(browser *websocket.Conn) {
			browser.MaxPayloadBytes = maximumInput
			var end TerminalEnd
			exitCode, err := runTerminal(browser, open)
			if end.ExitCode = exitCode; err != nil {
				end.Error = err.Error()
			}
			if api, ok := errors.AsType[*connect.Error](err); ok {
				end.Error = api.Message()
			}
			websocket.JSON.Send(browser, end)
		},
	}
	server.ServeHTTP(writer, request)
}

func runTerminal(browser *websocket.Conn, open func(context.Context) (*tunnel.Shell, error)) (exitCode int, err error) {
	ctx, cancel := context.WithCancel(browser.Request().Context())
	defer cancel()
	shell, err := open(ctx)
	if err != nil {
		return 0, err
	}
	defer shell.Close()
	defer context.AfterFunc(ctx, func() { shell.Close() })()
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
