package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	// defaultMessageDelay keeps a reboot, an update and a short failure quiet.
	defaultMessageDelay = 2 * time.Minute
	// maximumLines keeps a message below the limit of ntfy, which is 4096 bytes.
	maximumLines = 20
)

type condition int

const (
	// conditionUnknown changes nothing, for example while a host sleeps or a workload starts.
	conditionUnknown condition = iota
	conditionGood
	conditionBad
)

// finding is the present condition of a node, a disk, a workload or the backups of a stack.
type finding struct {
	id        string
	condition condition
	problem   model.Problem
}

// nodeReasons need a person. A maintenance hold does not, because a person set it.
var nodeReasons = []string{string(model.ReasonRuntimeUnavailable), string(model.ReasonStateUnwritable), string(model.ReasonRecoveryHold)}

// updateProblems compares the findings with the known problems and lets one message wait for all changes.
func (c *Controller) updateProblems(ctx context.Context, startedAt, now time.Time) error {
	disks, err := c.diskFindings(ctx, now)
	if err != nil {
		return err
	}
	return c.store.Write(ctx, actorController, func(tx *store.Tx) error {
		findings, err := c.findings(tx, startedAt, now)
		if err != nil {
			return err
		}
		findings = append(findings, disks...)
		known, err := tx.Problems()
		if err != nil {
			return err
		}
		var message model.Message
		for _, found := range findings {
			saved, exists := known[found.id]
			delete(known, found.id)
			next, keep := c.nextProblem(saved, exists, found, now)
			switch {
			case keep && next.Reported && !saved.Reported:
				message.Problems = append(message.Problems, next.Problem)
			case !keep && saved.Reported && !isForecast(found.id):
				message.Solved = append(message.Solved, saved.Problem)
			}
			switch {
			case keep && (!exists || next != saved):
				err = tx.SaveProblem(found.id, next)
			case !keep && exists:
				err = tx.RemoveProblem(found.id)
			}
			if err != nil {
				return err
			}
		}
		// The rest belongs to nodes and stacks that somebody removed.
		for id := range known {
			if err := tx.RemoveProblem(id); err != nil {
				return err
			}
		}
		if len(message.Problems)+len(message.Solved) == 0 {
			return nil
		}
		message.Title, message.Text = describe(message)
		return tx.AddMessage(message)
	})
}

// nextProblem returns the new state of a problem, and whether it must stay. A change counts only after the delay.
func (c *Controller) nextProblem(saved store.Problem, exists bool, found finding, now time.Time) (next store.Problem, keep bool) {
	delay := c.configuration.messageDelay()
	next = saved
	switch found.condition {
	case conditionBad:
		if !exists {
			return store.Problem{Problem: found.problem, Since: now}, true
		}
		if next.GoodSince = (time.Time{}); !next.Reported {
			next.Problem = found.problem
			next.Reported = now.Sub(saved.Since) >= delay
		}
		return next, true
	case conditionGood:
		if !exists || !saved.Reported {
			return next, false
		}
		if saved.GoodSince.IsZero() {
			next.GoodSince = now
		}
		return next, now.Sub(next.GoodSince) < delay
	}
	return next, exists
}

func (c *Controller) findings(tx *store.Tx, startedAt, now time.Time) ([]finding, error) {
	nodes, err := tx.Nodes()
	if err != nil {
		return nil, err
	}
	facts, err := c.readClusterFacts(tx)
	if err != nil {
		return nil, err
	}
	var findings []finding
	for _, node := range nodes {
		if !node.Approved {
			continue
		}
		findings = append(findings, c.nodeFinding(node, now.Sub(startedAt)))
		workloads, err := tx.NodeWorkloads(node.ID)
		if err != nil {
			return nil, err
		}
		for _, workload := range workloads {
			view := c.workloadView(node, workload, facts)
			for _, found := range append(callFindings(view), workloadFinding(view)) {
				if slices.Contains(c.fleet.node(node.ID).reasons, string(model.ReasonMaintenance)) {
					found.condition = conditionUnknown
				}
				findings = append(findings, found)
			}
		}
	}
	commits, err := c.commitFindings(tx)
	if err != nil {
		return nil, err
	}
	findings = append(findings, commits...)
	backups, err := backupFindings(tx, now)
	return append(findings, backups...), err
}

func (c *Controller) nodeFinding(node store.Node, running time.Duration) finding {
	found := finding{id: "node/" + node.ID, problem: model.Problem{Name: "The node " + node.Name, Node: node.Name}}
	live := c.fleet.node(node.ID)
	lost := live.heartbeatAge > unreachableAge
	if !live.heard {
		// The controller started without this node.
		if lost = running > unreachableAge; !lost {
			return found
		}
	}
	reason := slices.IndexFunc(live.reasons, func(reason string) bool { return slices.Contains(nodeReasons, reason) })
	switch {
	case live.sleeping(), slices.Contains(live.reasons, string(model.ReasonMaintenance)):
	case lost:
		found.condition, found.problem.Text = conditionBad, "does not answer"
	case reason >= 0:
		found.condition, found.problem.Text = conditionBad, "has the problem "+live.reasons[reason]
	default:
		found.condition = conditionGood
	}
	return found
}

func workloadFinding(view *pb.Workload) finding {
	name := view.GetStack() + "/" + view.GetName()
	found := finding{id: "workload/" + view.GetId(), problem: model.Problem{Name: name, Node: view.GetNode(), Stack: view.GetStack(), Workload: view.GetName()}}
	reason := model.Reason(view.GetStatus().GetReason())
	switch view.GetSummary() {
	case pb.Summary_SUMMARY_BLOCKED:
		// The node has the first problem, and the user has not finished the second one yet.
		if reason != model.ReasonRecoveryHold && reason != model.ReasonNotDeployed {
			found.condition, found.problem.Text = conditionBad, "has the problem "+string(reason)
		}
	case pb.Summary_SUMMARY_UNHEALTHY:
		found.condition, found.problem.Text = conditionBad, "is unhealthy"
	case pb.Summary_SUMMARY_FAILED:
		found.condition, found.problem.Text = conditionBad, "failed in its last run"
	case pb.Summary_SUMMARY_WAITING:
		if view.GetFresh() && (reason == model.ReasonVolumeNotReady || reason == model.ReasonImageUnavailable) {
			found.condition, found.problem.Text = conditionBad, "has the problem "+string(reason)
		}
	case pb.Summary_SUMMARY_RUNNING, pb.Summary_SUMMARY_ASLEEP, pb.Summary_SUMMARY_READY, pb.Summary_SUMMARY_STOPPED:
		found.condition = conditionGood
	}
	return found
}

func callFindings(view *pb.Workload) (findings []finding) {
	for _, call := range view.GetStatus().GetCalls() {
		found := finding{id: "call/" + view.GetId() + "/" + call.GetSchedule() + call.GetPath(), problem: model.Problem{
			Name: "The call of " + call.GetPath() + " in " + view.GetStack() + "/" + view.GetName(), Node: view.GetNode(), Stack: view.GetStack(), Workload: view.GetName(),
		}}
		switch {
		case !view.GetFresh() || call.GetNextAt() == nil:
		case call.GetLast().GetProblem() != "":
			found.condition, found.problem.Text = conditionBad, "failed: "+call.GetLast().GetProblem()
		default:
			found.condition = conditionGood
		}
		findings = append(findings, found)
	}
	return findings
}

func backupFindings(tx *store.Tx, now time.Time) ([]finding, error) {
	repositories, err := tx.BackupRepositories()
	if err != nil {
		return nil, err
	}
	var findings []finding
	for _, saved := range repositories {
		stack, err := tx.Stack(saved.Stack)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if stack.Backup == nil || stack.Backup.Target != saved.Target {
			continue
		}
		found := finding{id: "backup/" + saved.Path, condition: conditionGood, problem: model.Problem{Name: "The backup of " + saved.Stack, Stack: saved.Stack}}
		switch backups := saved.Status.Backups; {
		case saved.Status.Error != "":
			found.condition, found.problem.Text = conditionBad, "failed"
		case len(backups) > 0 && now.Sub(backups[0].At) > staleBackup:
			found.condition, found.problem.Text = conditionBad, "is older than two days"
		case saved.Status.Check != nil && saved.Status.Check.Error != "" && !saved.Status.Check.NoRoom && !stack.Backup.SkipCheck:
			found.condition, found.problem.Text = conditionBad, "did not start in a test"
		}
		findings = append(findings, found)
	}
	return findings, nil
}

// describe leaves out the details, because other people can read some channels.
func describe(message model.Message) (title, text string) {
	var lines []string
	for _, problem := range message.Problems {
		lines = append(lines, problem.Name+" "+problem.Text+".")
	}
	for _, problem := range message.Solved {
		lines = append(lines, problem.Name+" works again.")
	}
	switch {
	case len(lines) == 1:
		title = strings.TrimSuffix(lines[0], ".")
	case len(message.Problems) == 0:
		title = fmt.Sprintf("%d problems are over", len(lines))
	case len(message.Problems) == 1:
		title = strings.TrimSuffix(lines[0], ".")
	default:
		title = fmt.Sprintf("%d problems", len(message.Problems))
	}
	if extra := len(lines) - maximumLines; extra > 0 {
		lines = append(lines[:maximumLines], fmt.Sprintf("And %d more.", extra))
	}
	return title, strings.Join(lines, "\n") + "\nRun `fk status` for the details."
}
