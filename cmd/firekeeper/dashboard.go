package main

import (
	"cmp"
	"context"
	"io"
	"slices"
	"strconv"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

const (
	refreshInterval = 2 * time.Second
	dashboardEvents = 200
)

// section is one list of the dashboard.
type section int

const (
	appSection section = iota
	nodeSection
	eventSection
	jobSection
	sectionCount
)

var sectionTitles = [sectionCount]string{"Apps", "Nodes", "Events", "Jobs"}

// dashboard is the full-screen view of the cluster. The controller owns everything in it, and the dashboard only reads it again.
type dashboard struct {
	ctx           context.Context
	client        *client
	width, height int
	spinner       spinner.Model

	section section
	// selected holds the name of the selected row, because its place can change.
	selected [sectionCount]string
	details  bool
	logs     *logView
	prompt   *prompt

	cluster cluster
	// changes are the jobs that somebody started here and that still run. Their last progress stays visible until the next key.
	changes []string
	change  progress
	notice  string
}

// cluster is one reading of the controller.
type cluster struct {
	nodes     []*pb.Node
	workloads []*pb.Workload
	events    []*pb.Event
	jobs      []*pb.Job
	scoped    bool
	change    progress
	at        time.Time
	err       error
}

type refresh struct{}

func (c *client) runDashboard(ctx context.Context) error {
	c.messages = io.Discard // a line on stderr would break the picture
	_, err := tea.NewProgram(dashboard{ctx: ctx, client: c, spinner: newSpinner()}, tea.WithContext(ctx), tea.WithoutSignalHandler()).Run()
	if ctx.Err() != nil {
		return exitError{code: exitInterrupted}
	}
	return err
}

func (d dashboard) Init() tea.Cmd { return tea.Batch(d.load, d.spinner.Tick) }

func (d dashboard) load() tea.Msg {
	nodes, err := read(d.ctx, d.client.nodes.List, &pb.NodeServiceListRequest{})
	if err != nil {
		return cluster{err: err}
	}
	workloads, err := read(d.ctx, d.client.workloads.List, &pb.WorkloadServiceListRequest{})
	if err != nil {
		return cluster{err: err}
	}
	events, err := read(d.ctx, d.client.events.List, &pb.EventServiceListRequest{Page: &pb.Page{Limit: dashboardEvents}})
	scoped := connect.CodeOf(err) == connect.CodePermissionDenied
	if err != nil && !scoped {
		return cluster{err: err}
	}
	now := cluster{nodes: nodes.GetNodes(), workloads: workloads.GetWorkloads(), events: events.GetEvents(), at: time.Now(), scoped: scoped}
	if !scoped {
		pending, err := read(d.ctx, d.client.jobs.List, &pb.JobServiceListRequest{Page: &pb.Page{Limit: 100}, UnfinishedOnly: true})
		if err != nil {
			return cluster{err: err}
		}
		now.jobs = pending.Jobs
	}
	if len(d.changes) > 0 {
		if now.change, err = d.client.watchJobs(d.ctx, d.changes, true); err != nil {
			return cluster{err: err}
		}
	}
	// What needs a person comes first.
	slices.SortStableFunc(now.workloads, func(a, b *pb.Workload) int { return cmp.Compare(urgency(a), urgency(b)) })
	return now
}

func urgency(workload *pb.Workload) int {
	if summaryTones[workload.GetSummary()] == bad {
		return 0
	}
	return 1
}

func (d dashboard) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		d.width, d.height = message.Width, message.Height
		if d.logs != nil {
			d.logs.resize(d.width, d.height)
		}
	case refresh:
		return d, d.load
	case cluster:
		if message.err != nil { // the last good reading stays visible
			d.cluster.err = message.err
		} else {
			d.cluster = message
			if d.details && d.section == jobSection && !slices.Contains(d.names(), d.selected[jobSection]) {
				d.details = false
			}
			if len(d.changes) > 0 && len(message.change.steps) == len(d.changes) {
				d.change = message.change
			}
			if !slices.ContainsFunc(d.change.steps, step.runs) && len(d.change.steps) > 0 {
				d.changes = nil
			}
		}
		return d, tea.Tick(refreshInterval, func(time.Time) tea.Msg { return refresh{} })
	case spinner.TickMsg:
		var next tea.Cmd
		d.spinner, next = d.spinner.Update(message)
		return d, next
	case changed:
		d.notice = message.notice
		if len(message.jobs) > 0 {
			d.changes, d.change = message.jobs, progress{steps: []step{{name: "Saved.", tone: active}}}
		}
	case *prompt:
		d.prompt = message
	case logged:
		return d, d.logs.receive(message)
	case tea.KeyPressMsg:
		return d.press(message)
	}
	return d, nil
}

func (d dashboard) press(key tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case d.prompt != nil:
		return d.answer(key)
	case key.String() == "ctrl+c":
		return d, tea.Quit
	case d.logs != nil:
		if key.String() == "esc" || key.String() == "q" {
			d.logs.close()
			d.logs = nil
			return d, nil
		}
		return d, d.logs.scroll(key)
	}
	d.notice = ""
	if len(d.changes) == 0 {
		d.change = progress{}
	}
	switch key.String() {
	case "q":
		return d, tea.Quit
	case "esc", "backspace":
		d.details = false
	case "enter":
		d.details = d.section != eventSection && d.row() >= 0
		if d.details && d.section == jobSection {
			d.selected[jobSection] = d.cluster.jobs[d.row()].Id
		}
	case "tab", "right":
		d.section, d.details = (d.section+1)%sectionCount, false
	case "shift+tab", "left":
		d.section, d.details = (d.section+sectionCount-1)%sectionCount, false
	case "1", "2", "3", "4":
		d.section, d.details = section(key.String()[0]-'1'), false
	case "up", "k":
		d.move(-1)
	case "down", "j":
		d.move(1)
	case "pgup":
		d.move(-d.listHeight())
	case "pgdown":
		d.move(d.listHeight())
	default:
		return d.act(key.String())
	}
	return d, nil
}

// names returns the rows of the present section.
func (d dashboard) names() []string {
	var names []string
	switch d.section {
	case appSection:
		for _, workload := range d.cluster.workloads {
			names = append(names, workload.GetStack()+"/"+workload.GetName())
		}
	case nodeSection:
		for _, node := range d.cluster.nodes {
			names = append(names, node.GetName())
		}
	case jobSection:
		for _, job := range d.cluster.jobs {
			names = append(names, job.Id)
		}
	case eventSection:
		for _, event := range d.cluster.events {
			names = append(names, strconv.FormatUint(event.GetId(), 10))
		}
	}
	return names
}

// row returns the place of the selected row. It is the first one when the selected one is gone, and -1 in an empty list.
func (d dashboard) row() int {
	names := d.names()
	return min(max(slices.Index(names, d.selected[d.section]), 0), len(names)-1)
}

func (d *dashboard) move(rows int) {
	if names := d.names(); len(names) > 0 {
		d.selected[d.section] = names[min(max(d.row()+rows, 0), len(names)-1)]
	}
}

// workload returns the selected workload, or nil in another section.
func (d dashboard) workload() *pb.Workload {
	if row := d.row(); d.section == appSection && row >= 0 {
		return d.cluster.workloads[row]
	}
	return nil
}
