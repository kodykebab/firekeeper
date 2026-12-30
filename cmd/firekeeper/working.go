package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
)

// working shows that fk waits for something. The work can write lines above it.
func working(ctx context.Context, text string, work func(ctx context.Context, output io.Writer) error) error {
	if !isTerminal {
		return work(ctx, os.Stdout)
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	program := liveProgram(workView{text: text, started: time.Now(), spinner: newSpinner(), stop: stop})
	result := make(chan error, 1)
	go func() {
		lines := &lineWriter{program: program}
		err := work(ctx, lines)
		lines.flush()
		result <- err
		program.Send(workEnded{err})
	}()
	if _, err := program.Run(); err != nil {
		return errors.Join(err, <-result)
	}
	if err := <-result; ctx.Err() == nil || err == nil {
		return err
	}
	return context.Cause(ctx)
}

type workEnded struct{ err error }

type workView struct {
	text    string
	started time.Time
	spinner spinner.Model
	ended   *workEnded
	stop    context.CancelCauseFunc
}

func (v workView) Init() tea.Cmd { return v.spinner.Tick }

func (v workView) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if isInterrupt(message) {
		v.stop(exitError{exitInterrupted, errors.New("interrupted")})
		return v, nil
	}
	switch message := message.(type) {
	case workEnded:
		v.ended = &message
		return v, tea.Quit
	case spinner.TickMsg:
		var next tea.Cmd
		v.spinner, next = v.spinner.Update(message)
		return v, next
	}
	return v, nil
}

func (v workView) View() tea.View {
	symbol := paint(active, v.spinner.View())
	if v.ended != nil {
		if symbol = paint(good, "✓"); v.ended.err != nil {
			symbol = paint(bad, symbols[bad])
		}
	}
	return tea.NewView(symbol + " " + v.text + paint(faint, "  "+short(time.Since(v.started))) + "\n")
}

// lineWriter gives whole lines to a running program, because the program owns the last line of the terminal.
type lineWriter struct {
	program *tea.Program
	rest    []byte
}

func (w *lineWriter) Write(data []byte) (int, error) {
	w.rest = append(w.rest, data...)
	if end := bytes.LastIndexByte(w.rest, '\n'); end >= 0 {
		w.program.Println(strings.ReplaceAll(string(w.rest[:end]), "\r", ""))
		w.rest = slices.Clone(w.rest[end+1:])
	}
	return len(data), nil
}

func (w *lineWriter) flush() {
	if len(w.rest) > 0 {
		w.program.Println(string(w.rest))
		w.rest = nil
	}
}
