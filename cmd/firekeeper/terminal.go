package main

import (
	"os"
	"regexp"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"golang.org/x/term"
)

// tone says what a text means. Its color comes from the theme of the terminal.
type tone int

const (
	quiet tone = iota
	good
	active
	warning
	bad
	faint
	strong
)

var (
	// isTerminal is false for a pipe, a script and --json. Every output then stays plain, because programs read it.
	isTerminal = term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("TERM") != "dumb"
	// hasColors is false with NO_COLOR.
	hasColors = colorprofile.Detect(os.Stdout, os.Environ()) >= colorprofile.ANSI

	styles = map[tone]lipgloss.Style{
		good:    lipgloss.NewStyle().Foreground(lipgloss.Green),
		active:  lipgloss.NewStyle().Foreground(lipgloss.Blue),
		quiet:   lipgloss.NewStyle().Faint(true),
		warning: lipgloss.NewStyle().Foreground(lipgloss.Yellow),
		bad:     lipgloss.NewStyle().Foreground(lipgloss.Red),
		faint:   lipgloss.NewStyle().Faint(true),
		strong:  lipgloss.NewStyle().Bold(true),
	}
	// Each state has a symbol of its own, so nobody needs the color to understand it.
	symbols = map[tone]string{good: "●", active: "◐", quiet: "○", warning: "▲", bad: "✗"}

	quotedCommand = regexp.MustCompile("`[^`]+`")
)

func paint(as tone, text string) string {
	if !isTerminal || !hasColors || text == "" {
		return text
	}
	return styles[as].Render(text)
}

// mark puts the symbol of a state before its name.
func mark(as tone, text string) string {
	if !isTerminal {
		return text
	}
	if as == bad || as == warning {
		return paint(as, symbols[as]+" "+text)
	}
	return paint(as, symbols[as]) + " " + text
}

// prose shows the commands of a sentence in bold instead of between backquotes.
func prose(text string) string {
	if !isTerminal || !hasColors {
		return text
	}
	return quotedCommand.ReplaceAllStringFunc(text, func(command string) string { return paint(strong, strings.Trim(command, "`")) })
}

func warned(text string) string { return paint(warning, "warning:") + " " + prose(text) }

func terminalWidth() int {
	if width, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && width > 0 {
		return width
	}
	return 80
}

const (
	columnGap = 2
	// minimumWrap is the smallest width of a column that breaks its text into lines.
	minimumWrap = 24
)

// layout arranges rows for a person. The last column keeps its long texts inside the terminal. Without enough room, each
// of its texts goes below the row.
func layout(rows [][]string, width int) string {
	var widths []int
	for _, row := range rows {
		for index, cell := range row {
			if index == len(widths) {
				widths = append(widths, 0)
			}
			widths[index] = max(widths[index], lipgloss.Width(cell))
		}
	}
	last, before := len(widths)-1, 0
	for _, used := range widths[:last] {
		before += used + columnGap
	}
	below := width-before < min(minimumWrap, widths[last])
	var output strings.Builder
	for number, row := range rows {
		line := ""
		for index, cell := range row[:min(last, len(row))] {
			line += cell + strings.Repeat(" ", widths[index]-lipgloss.Width(cell)+columnGap)
		}
		text := ""
		if len(row) == len(widths) {
			text = row[last]
		}
		if below {
			output.WriteString(strings.TrimRight(line, " ") + "\n")
			if number > 0 && text != "" {
				output.WriteString(hanging(strings.Repeat(" ", columnGap), text, width))
			}
			continue
		}
		output.WriteString(strings.TrimRight(hanging(line, text, width), " \n") + "\n")
	}
	return output.String()
}

// hanging writes a text after its start, and keeps the later lines below the text.
func hanging(start, text string, width int) string {
	indent := lipgloss.Width(start)
	if width-indent >= minimumWrap {
		text = lipgloss.Wrap(text, width-indent, " ")
	}
	return start + strings.ReplaceAll(text, "\n", "\n"+strings.Repeat(" ", indent)) + "\n"
}

// withoutEmptyColumns leaves out the columns that have only a title.
func withoutEmptyColumns(rows [][]string) [][]string {
	kept := make([][]string, len(rows))
	for column := range rows[0] {
		filled := false
		for _, row := range rows[1:] {
			filled = filled || column < len(row) && row[column] != "" && row[column] != "-"
		}
		for index, row := range rows {
			if filled {
				cell := ""
				if column < len(row) {
					cell = row[column]
				}
				kept[index] = append(kept[index], cell)
			}
		}
	}
	return kept
}
