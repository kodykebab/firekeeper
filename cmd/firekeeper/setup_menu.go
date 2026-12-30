package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
)

type setupMenu struct {
	title          string
	options        []string
	selected       int
	done, canceled bool
}

func (m setupMenu) Init() tea.Cmd { return nil }
func (m setupMenu) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch k := key.String(); k {
	case "up", "k", "shift+tab":
		m.selected = (m.selected + len(m.options) - 1) % len(m.options)
	case "down", "j", "tab":
		m.selected = (m.selected + 1) % len(m.options)
	case "esc", "ctrl+c", "q":
		m.canceled = true
		return m, tea.Quit
	case "enter":
		m.done = true
		return m, tea.Quit
	default:
		if len(k) == 1 && k[0] >= '1' && int(k[0]-'1') < len(m.options) {
			m.selected = int(k[0] - '1')
		}
	}
	return m, nil
}
func (m setupMenu) View() tea.View {
	if m.canceled {
		return tea.NewView("")
	}
	if m.done {
		return tea.NewView(m.title + "  " + paint(strong, m.options[m.selected]) + "\n")
	}
	lines := []string{paint(strong, m.title)}
	for i, item := range m.options {
		row := fmt.Sprintf("%d. %s", i+1, item)
		if i == m.selected {
			row = paint(active, "> "+row)
		} else {
			row = "  " + row
		}
		lines = append(lines, row)
	}
	return tea.NewView(strings.Join(append(lines, paint(faint, "Arrows or number to select, Enter to continue, Esc to cancel")), "\n"))
}

func chooseSetup(ctx context.Context, title string, options ...string) (int, error) {
	result, err := tea.NewProgram(setupMenu{title: title, options: options}, tea.WithContext(ctx), tea.WithOutput(os.Stderr), tea.WithoutSignalHandler()).Run()
	if err != nil {
		return 0, err
	}
	m := result.(setupMenu)
	if !m.done {
		return 0, exitError{code: exitInterrupted}
	}
	return m.selected, nil
}

func setupLine(ctx context.Context, text string) (string, error) {
	fmt.Fprint(os.Stderr, text)
	line, err := interruptible(ctx, func() (string, error) { return bufio.NewReader(os.Stdin).ReadString('\n') })
	return strings.TrimSpace(line), err
}
