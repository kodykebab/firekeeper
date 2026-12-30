package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"golang.org/x/term"
)

const followInterval = 300 * time.Millisecond

// step is one part of a change that runs in the cluster.
type step struct {
	name string
	tone tone
	text string // what happens now, for a person who watches
	// report is the line for a script. It is empty while there is nothing to say.
	report string
	// advice names the next step after a failure.
	advice string
}

func (s step) runs() bool { return s.tone == active || s.tone == quiet }

// progress is the state of a change. It ends when done or err is set.
type progress struct {
	steps []step
	done  bool
	err   error
	// late is the error for the end of the longest wait.
	late error
}

type poll func(context.Context) (progress, error)

// follow shows a change until it ends or the wait is too long. The change itself continues without fk.
func follow(ctx context.Context, limit time.Duration, hint string, next poll) error {
	deadline := time.Now().Add(limit)
	if isTerminal {
		return followLive(ctx, deadline, hint, next)
	}
	var reports []string
	for {
		now, err := next(ctx)
		if err != nil {
			return err
		}
		for index, step := range now.steps {
			if index == len(reports) {
				reports = append(reports, "")
			}
			if step.report != "" && step.report != reports[index] {
				fmt.Println(step.report)
			}
			reports[index] = step.report
		}
		switch {
		case now.err != nil:
			return now.err
		case now.done:
			return nil
		case time.Now().After(deadline):
			return now.late
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(followInterval):
		}
	}
}

func followLive(ctx context.Context, deadline time.Time, hint string, next poll) error {
	view := followView{ctx: ctx, next: next, deadline: deadline, hint: hint, started: time.Now(), ended: map[string]time.Duration{}, spinner: newSpinner()}
	program := liveProgram(view)
	defer context.AfterFunc(ctx, func() { program.Send(interrupted{}) })()
	last, err := program.Run()
	if err != nil {
		return err
	}
	ended := last.(followView)
	switch {
	case ended.stopped:
		return exitError{code: exitInterrupted}
	case ended.failure != nil:
		return ended.failure
	case ended.now.err != nil:
		return exitError{code: exitUnfinished} // the view already shows the reason
	case !ended.now.done:
		return ended.now.late
	}
	return nil
}

// liveProgram draws below the present line until the view ends. It reads Ctrl-C as a key, because the terminal would write
// ^C into the view. A manifest that comes from a pipe leaves no keys to read.
func liveProgram(view tea.Model) *tea.Program {
	options := []tea.ProgramOption{tea.WithOutput(os.Stdout), tea.WithoutSignalHandler()}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		options = append(options, tea.WithInput(nil))
	}
	return tea.NewProgram(view, options...)
}

func isInterrupt(message tea.Msg) bool {
	if key, pressed := message.(tea.KeyPressMsg); pressed {
		return key.String() == "ctrl+c"
	}
	_, signaled := message.(interrupted)
	return signaled
}

func newSpinner() spinner.Model { return spinner.New(spinner.WithSpinner(spinner.MiniDot)) }

type (
	interrupted struct{}
	polled      struct {
		now progress
		err error
	}
	pollAgain struct{}
)

type followView struct {
	ctx      context.Context
	next     poll
	deadline time.Time
	hint     string
	started  time.Time
	// ended holds how long each step took.
	ended   map[string]time.Duration
	spinner spinner.Model
	width   int
	now     progress
	failure error
	over    bool
	stopped bool
}

func (v followView) poll() tea.Msg {
	now, err := v.next(v.ctx)
	return polled{now, err}
}

func (v followView) Init() tea.Cmd { return tea.Batch(v.poll, v.spinner.Tick) }

func (v followView) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if isInterrupt(message) {
		v.over, v.stopped = true, true
		return v, tea.Quit
	}
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		v.width = message.Width
	case pollAgain:
		return v, v.poll
	case polled:
		if message.err != nil {
			v.failure, v.over = message.err, true
			return v, tea.Quit
		}
		v.now = message.now
		for _, step := range v.now.steps {
			if _, known := v.ended[step.name]; !known && !step.runs() {
				v.ended[step.name] = time.Since(v.started)
			}
		}
		if v.now.done || v.now.err != nil || time.Now().After(v.deadline) {
			v.over = true
			return v, tea.Quit
		}
		return v, tea.Tick(followInterval, func(time.Time) tea.Msg { return pollAgain{} })
	case spinner.TickMsg:
		var next tea.Cmd
		v.spinner, next = v.spinner.Update(message)
		return v, next
	}
	return v, nil
}

func (v followView) View() tea.View {
	var output strings.Builder
	names := 0
	for _, step := range v.now.steps {
		names = max(names, lipgloss.Width(step.name))
	}
	for _, step := range v.now.steps {
		symbol, took := paint(step.tone, symbols[step.tone]), v.ended[step.name]
		if step.runs() {
			took = time.Since(v.started)
			if step.tone == active && !v.over {
				symbol = paint(active, v.spinner.View())
			}
		}
		if step.tone == good {
			symbol = paint(good, "✓")
		}
		text := step.text
		if took >= time.Second {
			text += paint(faint, "  "+short(took))
		}
		if step.advice != "" {
			text += "\n" + prose(step.advice)
		}
		start := symbol + " " + step.name + strings.Repeat(" ", names-lipgloss.Width(step.name)+columnGap)
		output.WriteString(hanging(start, text, v.width))
	}
	if v.over && v.failure == nil && !v.now.done && v.now.err == nil {
		output.WriteString("The change continues. Follow it with: " + paint(strong, v.hint) + "\n")
	} else if !v.over && len(v.now.steps) > 0 {
		output.WriteString(paint(faint, "Ctrl-C stops watching. The change continues.") + "\n")
	}
	return tea.NewView(output.String())
}
