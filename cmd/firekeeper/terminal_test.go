package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// inTerminal runs a test as if a person without colors watched.
func inTerminal(t *testing.T) {
	terminal, colors := isTerminal, hasColors
	isTerminal, hasColors = true, false
	t.Cleanup(func() { isTerminal, hasColors = terminal, colors })
}

func TestLayoutStaysInsideTheTerminal(t *testing.T) {
	rows := [][]string{{"WORKLOAD", "STATE", "REASON"}, {"shop/web", "● running"}, {"shop/worker", "✗ blocked", "the workload started five times in ten minutes and failed"}}
	for _, width := range []int{200, 60, 40} {
		text := layout(rows, width)
		for line := range strings.Lines(text) {
			if lipgloss.Width(strings.TrimSuffix(line, "\n")) > width {
				t.Errorf("with %d columns, this line is too long: %q", width, line)
			}
		}
		if got := strings.Join(strings.Fields(text), " "); !strings.Contains(got, "five times in ten minutes and failed") {
			t.Errorf("with %d columns, a part of the reason is missing:\n%s", width, text)
		}
	}
	if got := layout(rows, 40); !strings.Contains(got, "✗ blocked\n  the workload") {
		t.Errorf("a narrow terminal needs the reason below its row:\n%s", got)
	}
}

func TestColumnsWithoutValuesDisappear(t *testing.T) {
	got := withoutEmptyColumns([][]string{{"NODE", "NOT READY", "SYSTEM"}, {"arch", "", "Linux"}, {"attic", "-"}})
	if text := layout(got, 80); text != "NODE   SYSTEM\narch   Linux\nattic\n" {
		t.Errorf("got\n%s", text)
	}
}

func press(key string) tea.KeyPressMsg {
	switch key {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	return tea.KeyPressMsg{Code: rune(key[0]), Text: key}
}

func TestQuestionNeedsAClearYes(t *testing.T) {
	for keys, want := range map[string]question{
		"enter":           {answered: true},
		"y":               {answered: true, yes: true},
		"n":               {answered: true},
		"left enter":      {answered: true, yes: true},
		"left left enter": {answered: true},
		"left ctrl+c":     {answered: true, stopped: true},
		"x":               {},
	} {
		var model tea.Model = question{}
		for key := range strings.FieldsSeq(keys) {
			model, _ = model.Update(press(key))
		}
		if model != want {
			t.Errorf("%s: got %+v, want %+v", keys, model, want)
		}
	}
}

func TestFollowViewEndsWithTheChange(t *testing.T) {
	inTerminal(t)
	view := func(deadline time.Duration) followView {
		return followView{deadline: time.Now().Add(deadline), started: time.Now(), hint: "fk job 1", ended: map[string]time.Duration{}, spinner: newSpinner(), width: 80}
	}
	running := progress{steps: []step{{name: "shop/web", tone: active, text: "starting"}}, late: errors.New("late")}
	failed := progress{steps: []step{{name: "shop/web", tone: bad, text: "No image.", advice: "Run `fk retry`."}}, err: errors.New("failed")}
	complete := progress{steps: []step{{name: "shop/web", tone: good, text: "complete"}}, done: true}
	for name, test := range map[string]struct {
		view     followView
		message  tea.Msg
		ends     bool
		contains string
	}{
		"running":     {view(time.Minute), polled{now: running}, false, "Ctrl-C stops watching"},
		"complete":    {view(time.Minute), polled{now: complete}, true, "✓ shop/web  complete"},
		"failed":      {view(time.Minute), polled{now: failed}, true, "✗ shop/web  No image.\n            Run `fk retry`."},
		"too long":    {view(-time.Minute), polled{now: running}, true, "The change continues. Follow it with: fk job 1"},
		"interrupted": {view(time.Minute), press("ctrl+c"), true, "The change continues. Follow it with: fk job 1"},
	} {
		model, _ := test.view.Update(test.message)
		got := model.(followView)
		if got.over != test.ends {
			t.Errorf("%s: over is %t", name, got.over)
		}
		if text := got.View().Content; !strings.Contains(text, test.contains) {
			t.Errorf("%s: %q is missing in\n%s", name, test.contains, text)
		}
	}
}

// A script reads each report once, also when a later poll repeats it.
func TestFollowInAScriptPrintsEachReportOnce(t *testing.T) {
	reports := []string{"", "copying", "copying", "running"}
	polls := 0
	output := captureOutput(t, func() {
		err := follow(t.Context(), time.Minute, "", func(context.Context) (progress, error) {
			report := reports[polls]
			polls++
			return progress{steps: []step{{report: report}}, done: polls == len(reports)}, nil
		})
		if err != nil {
			t.Error(err)
		}
	})
	if output != "copying\nrunning\n" {
		t.Errorf("got %q", output)
	}
}

func captureOutput(t *testing.T, run func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	before := os.Stdout
	os.Stdout = writer
	defer func() { os.Stdout = before }()
	run()
	writer.Close()
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(output)
}

func TestPullTestOutput(t *testing.T) {
	output := captureOutput(t, func() {
		printDeploys(&pb.DeployServiceListResponse{PullTests: []*pb.Deploy{{
			Id: "test-id-123", State: pb.DeployState_DEPLOY_STATE_FAILED, Problem: "command failed",
			Commit: &pb.DeployedCommit{PullRequest: 18, Id: "abcdef123456789"},
		}}}, false)
	})
	for _, want := range []string{"Pull request tests", "test-id-", "#18", "abcdef1", "command failed"} {
		if !strings.Contains(output, want) {
			t.Fatalf("missing %q in %q", want, output)
		}
	}
}
