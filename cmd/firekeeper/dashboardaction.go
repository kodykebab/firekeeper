package main

import (
	"bytes"
	"cmp"
	"context"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// action is a change of one workload. An action that stops the workload has a question.
type action struct {
	key, name string
	question  string
	fits      func(*pb.Workload) bool
	run       func(context.Context, *client, []*pb.Target) ([]string, error)
}

var actions = []action{
	{
		key: "a", name: "start", fits: func(workload *pb.Workload) bool { return !isWanted(workload) },
		run: func(ctx context.Context, c *client, targets []*pb.Target) ([]string, error) {
			response, err := change(ctx, c, c.workloads.Start, &pb.StartRequest{Targets: targets})
			return response.GetJobIds(), err
		},
	},
	{
		key: "r", name: "restart", question: "Restart %s? It can stop for a moment.", fits: isWanted,
		run: func(ctx context.Context, c *client, targets []*pb.Target) ([]string, error) {
			response, err := change(ctx, c, c.workloads.Restart, &pb.RestartRequest{Targets: targets})
			return response.GetJobIds(), err
		},
	},
	{
		key: "x", name: "stop", question: "Stop %s?", fits: isWanted,
		run: func(ctx context.Context, c *client, targets []*pb.Target) ([]string, error) {
			response, err := change(ctx, c, c.workloads.Stop, &pb.StopRequest{Targets: targets})
			return response.GetJobIds(), err
		},
	},
	{
		key: "t", name: "try again", fits: func(workload *pb.Workload) bool { return workload.GetSummary() == pb.Summary_SUMMARY_BLOCKED },
		run: func(ctx context.Context, c *client, targets []*pb.Target) ([]string, error) {
			response, err := change(ctx, c, c.workloads.Retry, &pb.RetryRequest{Targets: targets})
			return response.GetJobIds(), err
		},
	},
	{
		key: "b", name: "roll back", question: "Go back to the image that %s had before? It can stop for a moment.",
		fits: func(workload *pb.Workload) bool {
			return isWanted(workload) && !workload.GetExisting() && isContainer(workload)
		},
		run: func(ctx context.Context, c *client, targets []*pb.Target) ([]string, error) {
			response, err := change(ctx, c, c.deploys.Rollback, &pb.RollbackRequest{Target: targets[0]})
			return response.GetJobIds(), err
		},
	},
}

func isWanted(workload *pb.Workload) bool {
	return workload.GetDesired() == pb.DesiredState_DESIRED_STATE_RUNNING
}

func isContainer(workload *pb.Workload) bool {
	return workload.GetKind() == pb.WorkloadKind_WORKLOAD_KIND_CONTAINER
}

// changed is the result of an action.
type changed struct {
	jobs   []string
	notice string
}

func failed(err error) changed { return changed{notice: mark(bad, prose(sentence("", message(err))))} }

// prompt asks before an action that stops a workload.
type prompt struct {
	warning string
	question
	run tea.Cmd
}

func (d dashboard) act(key string) (tea.Model, tea.Cmd) {
	workload := d.workload()
	if workload == nil {
		return d, nil
	}
	name := workload.GetStack() + "/" + workload.GetName()
	switch {
	case key == "l" && isContainer(workload):
		d.logs = newLogView(d.ctx, name, d.width, d.height)
		return d, d.logs.open(d.client, workload.GetId())
	case key == "s" && isContainer(workload):
		return d, openTerminal("shell", name)
	case key == "s" && workload.GetHasSsh():
		return d, openTerminal("ssh", name)
	}
	for _, action := range actions {
		if action.key != key || !action.fits(workload) {
			continue
		}
		run := func() tea.Msg {
			jobs, err := action.run(d.ctx, d.client, targets([]*pb.Workload{workload}))
			if err != nil {
				return failed(err)
			}
			return changed{jobs: jobs}
		}
		if action.question == "" {
			return d, run
		}
		d.prompt = &prompt{warning: workload.GetWarning(), question: question{text: strings.ReplaceAll(action.question, "%s", name)}, run: run}
		if key == "b" {
			return d, d.warnAboutRollback(*d.prompt, workload.GetId())
		}
	}
	return d, nil
}

// warnAboutRollback asks the controller whether the node has room for both versions. The question comes with the answer.
func (d *dashboard) warnAboutRollback(asked prompt, id string) tea.Cmd {
	d.prompt = nil
	return func() tea.Msg {
		deploys, err := read(d.ctx, d.client.deploys.List, &pb.DeployServiceListRequest{WorkloadId: id})
		if err != nil {
			return failed(err)
		}
		asked.warning = cmp.Or(deploys.GetSwitchWarning(), asked.warning)
		return &asked
	}
}

func (d dashboard) answer(key tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	model, _ := d.prompt.question.Update(key)
	asked := *d.prompt
	asked.question = model.(question)
	if !asked.answered {
		d.prompt = &asked
		return d, nil
	}
	d.prompt = nil
	if asked.yes {
		return d, asked.run
	}
	return d, nil
}

// openTerminal gives the terminal to another fk, because a shell takes every key.
func openTerminal(command, name string) tea.Cmd {
	program, err := os.Executable()
	if err != nil {
		return func() tea.Msg { return failed(err) }
	}
	var problem bytes.Buffer
	shell := exec.Command(program, command, name)
	if command == "shell" { // its stderr has only the errors of fk
		shell.Stderr = &problem
	}
	return tea.ExecProcess(shell, func(err error) tea.Msg {
		if text := strings.TrimPrefix(strings.TrimSpace(problem.String()), "fk: "); text != "" {
			return changed{notice: mark(bad, prose(sentence("", text)))}
		}
		return changed{} // the exit code is that of the last command in the shell
	})
}
