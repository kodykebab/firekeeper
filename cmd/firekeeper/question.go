package main

import (
	"context"
	"os"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"
)

// question asks for yes or no. Enter alone means no.
type question struct {
	text          string
	yes, answered bool
	stopped       bool
}

func (question) Init() tea.Cmd { return nil }

func (q question) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	key, pressed := message.(tea.KeyPressMsg)
	if !pressed {
		return q, nil
	}
	switch key.String() {
	case "left", "right", "tab", "h", "l":
		q.yes = !q.yes
		return q, nil
	case "y", "Y":
		q.yes = true
	case "n", "N", "esc", "q":
		q.yes = false
	case "ctrl+c":
		q.yes, q.stopped = false, true
	case "enter":
	default:
		return q, nil
	}
	q.answered = true
	return q, tea.Quit
}

func (q question) View() tea.View {
	if q.answered {
		answer := "no"
		if q.yes {
			answer = "yes"
		}
		return tea.NewView(paint(strong, q.text) + " " + answer + "\n")
	}
	yes, no := "  Yes  ", paint(strong, "[ No ]")
	if q.yes {
		yes, no = paint(strong, "[ Yes ]"), "  No  "
	}
	return tea.NewView(paint(strong, q.text) + "  " + yes + " " + no + "\n" + paint(faint, "y or n, or choose with the arrow keys and press Enter"))
}

// canAsk is false when stderr goes to a file.
func canAsk() bool { return term.IsTerminal(int(os.Stderr.Fd())) && os.Getenv("TERM") != "dumb" }

// ask shows a question on stderr, because stdout can go to a file.
func ask(ctx context.Context, text string) (bool, error) {
	ended, err := tea.NewProgram(question{text: text}, tea.WithContext(ctx), tea.WithInput(os.Stdin), tea.WithOutput(os.Stderr), tea.WithoutSignalHandler()).Run()
	if ctx.Err() != nil {
		return false, exitError{code: exitInterrupted}
	}
	if err != nil {
		return false, err
	}
	answer := ended.(question)
	if answer.stopped {
		return false, exitError{code: exitInterrupted}
	}
	return answer.yes, nil
}
