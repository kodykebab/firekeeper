package main

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func (d dashboard) View() tea.View {
	view := tea.NewView("")
	view.AltScreen, view.WindowTitle = true, "Firekeeper"
	if d.width == 0 {
		return view
	}
	if d.logs != nil {
		view.SetContent(d.logs.render(d.width))
		return view
	}
	bottom := d.bottom()
	space := max(d.height-2-len(bottom), 1)
	body := d.body(space)
	for len(body) < space {
		body = append(body, "")
	}
	lines := append([]string{d.header(), ""}, append(body[:space], bottom...)...)
	for index, line := range lines {
		lines[index] = ansi.Truncate(line, d.width, "…")
	}
	view.SetContent(strings.Join(lines[:min(len(lines), d.height)], "\n"))
	return view
}

func (d dashboard) header() string {
	var titles []string
	for index, title := range sectionTitles {
		if section(index) == d.section {
			titles = append(titles, paint(strong, "[ "+title+" ]"))
		} else {
			titles = append(titles, "  "+paint(faint, title)+"  ")
		}
	}
	left, right := strings.Join(titles, ""), d.health()
	return left + strings.Repeat(" ", max(d.width-lipgloss.Width(left)-lipgloss.Width(right), columnGap)) + right
}

// health says in a few words whether everything works.
func (d dashboard) health() string {
	if d.cluster.at.IsZero() {
		return ""
	}
	online, failing := 0, 0
	for _, node := range d.cluster.nodes {
		if as := connectivityTones[node.GetConnectivity()]; as == good || node.GetConnectivity() == pb.Connectivity_CONNECTIVITY_SLEEPING {
			online++
		}
	}
	for _, workload := range d.cluster.workloads {
		if as := summaryTones[workload.GetSummary()]; as == bad || as == warning {
			failing++
		}
	}
	nodes, apps := mark(good, "all nodes connected"), mark(good, "all apps work")
	if len(d.cluster.nodes) == 0 {
		nodes = mark(quiet, "no visible nodes")
	}
	if len(d.cluster.workloads) == 0 {
		apps = mark(quiet, "no visible apps")
	}
	if lost := len(d.cluster.nodes) - online; lost > 0 {
		nodes = mark(bad, fmt.Sprintf("%d of %d nodes lost", lost, len(d.cluster.nodes)))
	}
	if failing > 0 {
		apps = mark(bad, fmt.Sprintf("%d of %d apps have a problem", failing, len(d.cluster.workloads)))
	}
	if pending := len(d.cluster.jobs); pending > 0 {
		count := fmt.Sprint(pending)
		if pending == 100 {
			count = "100+"
		}
		return mark(active, count+" pending") + "   " + nodes + "   " + apps
	}
	return nodes + "   " + apps
}

func (d dashboard) body(height int) []string {
	switch {
	case d.cluster.at.IsZero():
		return []string{paint(active, d.spinner.View()) + " Connecting"}
	case d.cluster.scoped && (d.section == eventSection || d.section == jobSection):
		return []string{"Cluster history requires a cluster viewer grant."}
	case d.row() < 0:
		return []string{[sectionCount]string{"No apps yet. Deploy one with " + paint(strong, "fk deploy") + " or " + paint(strong, "fk apply") + ".", "No nodes yet. Add one with " + paint(strong, "fk node invite") + ".", "No events yet.", "No unfinished jobs. Use fk job for recent history."}[d.section]}
	case d.details && d.section == jobSection:
		j := d.cluster.jobs[d.row()]
		return lines(factText([][]string{{"Job", j.Id}, {"Workload", j.Stack + "/" + j.Workload}, {"Kind", j.Kind}, {"State", word(j.State, "JOB_STATE_")}, {"Reason", sentence(j.Reason, j.Detail)}, {"Created", localTime(j.CreatedAt)}, {"By", j.Actor}}, d.width))
	case d.details && d.section == appSection:
		return d.workloadPage()
	case d.details:
		return lines(factText(nodeFacts(d.cluster.nodes[d.row()]), d.width))
	}
	return d.list(height)
}

// lines splits a text that ends with a new line.
func lines(text string) []string { return strings.Split(strings.TrimSuffix(text, "\n"), "\n") }

// list shows the part of the rows around the selected one.
func (d dashboard) list(height int) []string {
	var rows [][]string
	switch d.section {
	case appSection:
		rows = workloadRows(d.cluster.workloads)
	case nodeSection:
		rows = nodeRows(d.cluster.nodes)
	case jobSection:
		rows = [][]string{{"WORKLOAD", "STATE", "JOB", "REASON"}}
		for _, j := range d.cluster.jobs {
			rows = append(rows, []string{j.Stack + "/" + j.Workload, mark(jobTones[j.State], word(j.State, "JOB_STATE_")), j.Kind, sentence(j.Reason, j.Detail)})
		}
	case eventSection:
		rows = [][]string{{"TIME", "PLACE", "EVENT"}}
		for _, event := range d.cluster.events {
			rows = append(rows, []string{short(time.Since(event.GetTime().AsTime())) + " ago", eventPlace(event), mark(severityTones[event.GetSeverity()], event.GetMessage())})
		}
	}
	const unlimited = 1 << 16 // one row is one line, and View cuts it
	text := lines(tableText(rows, unlimited))
	row, height := d.row(), max(height-1, 1)
	first := min(max(row-height/2, 0), max(len(text)-1-height, 0))
	visible := []string{"  " + text[0]}
	for index := first; index < min(first+height, len(text)-1); index++ {
		cursor := "  "
		if index == row {
			cursor = paint(active, "❯ ")
		}
		visible = append(visible, cursor+text[index+1])
	}
	return visible
}

func (d dashboard) workloadPage() []string {
	workload := d.workload()
	page := lines(factText(workloadFacts(workload), d.width))
	title := false
	for _, event := range d.cluster.events {
		if event.GetStack() != workload.GetStack() || event.GetWorkload() != workload.GetName() {
			continue
		}
		if !title {
			page, title = append(page, "", paint(faint, "LAST EVENTS")), true
		}
		page = append(page, lines(eventText(event, d.width))...)
	}
	return page
}

// listHeight is the number of rows that a page key moves.
func (d dashboard) listHeight() int { return max(d.height/2, 1) }

// bottom explains the selected row, the running change and the keys.
func (d dashboard) bottom() []string {
	bottom := []string{""}
	if d.prompt != nil {
		if d.prompt.warning != "" {
			bottom = append(bottom, lines(hanging("", warned(d.prompt.warning), d.width))...)
		}
		return append(bottom, lines(d.prompt.question.View().Content)...)
	}
	if workload := d.workload(); workload != nil && !d.details {
		if text := workload.GetAdvice(); text != "" {
			bottom = append(bottom, lines(hanging("", mark(bad, prose(text)), d.width))...)
		}
		if text := workload.GetWarning(); text != "" {
			bottom = append(bottom, lines(hanging("", mark(warning, prose(text)), d.width))...)
		}
	}
	for _, step := range d.change.steps {
		symbol := paint(step.tone, symbols[step.tone])
		if step.tone == active {
			symbol = paint(active, d.spinner.View())
		}
		bottom = append(bottom, symbol+" "+step.name+"  "+step.text)
	}
	if d.notice != "" {
		bottom = append(bottom, lines(hanging("", d.notice, d.width))...)
	}
	if d.cluster.err != nil {
		text := sentence("", message(d.cluster.err))
		if !d.cluster.at.IsZero() {
			text += " You see the state of " + short(time.Since(d.cluster.at)) + " ago."
		}
		bottom = append(bottom, lines(hanging("", mark(bad, text), d.width))...)
	}
	return append(bottom, d.keys())
}

func (d dashboard) keys() string {
	var keys []string
	add := func(key, name string) { keys = append(keys, paint(strong, key)+" "+paint(faint, name)) }
	if d.details {
		add("esc", "back")
	} else if d.section != eventSection && d.row() >= 0 {
		add("enter", "details")
	}
	if workload := d.workload(); workload != nil {
		if isContainer(workload) {
			add("l", "logs")
		}
		if isContainer(workload) || workload.GetHasSsh() {
			add("s", "shell")
		}
		for _, action := range actions {
			if action.fits(workload) {
				add(action.key, action.name)
			}
		}
	}
	add("tab", "next list")
	add("q", "quit")
	line, help := strings.Join(keys, "   "), "   fk --help lists all commands"
	if lipgloss.Width(line+help) <= d.width {
		line += paint(faint, help)
	}
	return line
}

func (l *logView) render(width int) string {
	end := l.end
	if end == "" && !l.view.AtBottom() {
		end = "New output is below."
	}
	keys := paint(strong, "esc") + " " + paint(faint, "back") + "   " + paint(strong, "↑ ↓") + " " + paint(faint, "scroll") + "   " + paint(strong, "end") + " " + paint(faint, "newest") + "   " + end
	return ansi.Truncate(paint(strong, l.name)+paint(faint, "  output"), width, "…") + "\n" + l.view.View() + "\n\n" + ansi.Truncate(keys, width, "…")
}
