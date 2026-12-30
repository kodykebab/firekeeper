package main

import (
	"context"
	"strings"
	"unicode"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"connectrpc.com/connect"
	"github.com/charmbracelet/x/ansi"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

const (
	firstLogLines   = 200
	maximumLogLines = 5000
	// logFrame is the title and the line with the keys.
	logFrame = 3
)

// logView follows the output of one container.
type logView struct {
	name   string
	ctx    context.Context
	close  context.CancelFunc
	stream *connect.ServerStreamForClient[pb.StreamLogsResponse]
	view   viewport.Model
	lines  []string // the last one is not complete
	end    string
}

// logged is the next part of the output of one view.
type logged struct {
	view   *logView
	stream *connect.ServerStreamForClient[pb.StreamLogsResponse]
	text   string
	ended  bool
	err    error
}

func newLogView(ctx context.Context, name string, width, height int) *logView {
	ctx, cancel := context.WithCancel(ctx)
	logs := &logView{name: name, ctx: ctx, close: cancel, view: viewport.New(), lines: []string{""}}
	logs.view.SoftWrap = true
	logs.resize(width, height)
	return logs
}

func (l *logView) resize(width, height int) {
	l.view.SetWidth(width)
	l.view.SetHeight(max(height-logFrame, 1))
}

func (l *logView) open(c *client, id string) tea.Cmd {
	return func() tea.Msg {
		stream, err := c.workloads.StreamLogs(l.ctx, connect.NewRequest(&pb.StreamLogsRequest{WorkloadId: id, Follow: true, Tail: firstLogLines}))
		return logged{view: l, stream: stream, ended: err != nil, err: err}
	}
}

func (l *logView) next() tea.Msg {
	if l.stream.Receive() {
		return logged{view: l, text: string(l.stream.Msg().GetData())}
	}
	err := l.stream.Err()
	l.stream.Close()
	return logged{view: l, ended: true, err: err}
}

// receive shows a part of the output and asks for the next one. A closed view gets its last part too late.
func (l *logView) receive(part logged) tea.Cmd {
	if part.view != l {
		if part.stream != nil {
			part.stream.Close()
		}
		return nil
	}
	if part.stream != nil {
		l.stream = part.stream
	}
	if part.ended {
		l.end = "The output ended."
		if part.err != nil {
			l.end = mark(bad, sentence("", message(part.err)))
		}
		return nil
	}
	if part.text != "" {
		l.add(part.text)
	}
	return l.next
}

func (l *logView) add(text string) {
	atBottom := l.view.AtBottom()
	added := strings.Split(printableOutput(text), "\n")
	l.lines[len(l.lines)-1] += added[0]
	l.lines = append(l.lines, added[1:]...)
	l.lines = l.lines[max(len(l.lines)-maximumLogLines, 0):]
	l.view.SetContentLines(l.lines)
	if atBottom {
		l.view.GotoBottom()
	}
}

func (l *logView) scroll(key tea.KeyPressMsg) (next tea.Cmd) {
	switch key.String() {
	case "end", "G":
		l.view.GotoBottom()
	case "home", "g":
		l.view.GotoTop()
	default:
		l.view, next = l.view.Update(key)
	}
	return next
}

// printableOutput keeps a container from moving the cursor or changing the colors of the dashboard.
func printableOutput(text string) string {
	return strings.Map(func(character rune) rune {
		if character != '\n' && unicode.IsControl(character) {
			return -1
		}
		return character
	}, strings.ReplaceAll(ansi.Strip(text), "\t", "    "))
}
