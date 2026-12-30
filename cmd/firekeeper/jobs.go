package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// patience is the longest wait of a person who did not name one. The agent lets a download take this long.
const patience = 30 * time.Minute

type waitOptions struct {
	wait    bool
	timeout time.Duration
	given   *pflag.FlagSet
}

func (o *waitOptions) register(command *cobra.Command) {
	o.given = command.Flags()
	o.given.BoolVar(&o.wait, "wait", false, "wait until the change is complete. In a terminal, only --wait=false returns at once")
	o.given.DurationVar(&o.timeout, "timeout", 2*time.Minute, "longest wait. In a terminal, the default is 30m")
}

func (o waitOptions) waits() bool { return o.wait || isTerminal && !o.given.Changed("wait") }

func (o waitOptions) limit() time.Duration {
	if isTerminal && o.given != nil && !o.given.Changed("timeout") {
		return patience
	}
	return o.timeout
}

// finish prints the jobs, and waits for them when somebody watches or asked for it.
func (c *client) finish(ctx context.Context, jobs []string, waiting waitOptions) error {
	if len(jobs) == 0 {
		fmt.Println("Nothing to change.")
		return nil
	}
	hint := "fk job " + jobs[0]
	if !waiting.waits() {
		fmt.Printf("Saved. Follow it with: %s\n", hint)
		return nil
	}
	if isTerminal {
		return follow(ctx, waiting.limit(), hint, func(ctx context.Context) (progress, error) { return c.watchJobs(ctx, jobs, waiting.wait) })
	}
	deadline := time.Now().Add(waiting.limit())
	for _, id := range jobs {
		if err := follow(ctx, time.Until(deadline), hint, func(ctx context.Context) (progress, error) { return c.job(ctx, id) }); err != nil {
			return err
		}
	}
	return nil
}

// job returns the progress of one job.
func (c *client) job(ctx context.Context, id string) (progress, error) {
	response, err := read(ctx, c.jobs.Get, &pb.JobServiceGetRequest{Id: id})
	if err != nil {
		return progress{}, err
	}
	job := response.GetJob()
	name, state := job.GetStack()+"/"+job.GetWorkload(), word(job.GetState(), "JOB_STATE_")
	of := job.GetKind() + " of " + name
	now := step{name: name, tone: active, text: state}
	result := progress{late: exitError{exitUnfinished, fmt.Errorf("%s is still %s and continues. `fk status` shows the reason", of, state)}}
	switch job.GetState() {
	case pb.JobState_JOB_STATE_SUCCEEDED:
		now.tone, now.text, now.report, result.done = good, "complete", of+" is complete", true
	case pb.JobState_JOB_STATE_SUPERSEDED:
		now.tone, now.text = warning, "another change replaced this one"
	case pb.JobState_JOB_STATE_BLOCKED, pb.JobState_JOB_STATE_FAILED:
		now.tone, now.text = bad, sentence(job.GetReason(), job.GetDetail())
	}
	if !now.runs() && !result.done {
		result.err = exitError{exitUnfinished, fmt.Errorf("%s is %s: %s %s", of, state, job.GetReason(), job.GetDetail())}
	}
	result.steps = []step{now}
	return result, nil
}

// watchJobs joins the jobs with what their workloads do now. Unless the user asked to wait, it does not wait for a node that
// does not answer.
func (c *client) watchJobs(ctx context.Context, ids []string, waitForNodes bool) (all progress, err error) {
	workloads, err := read(ctx, c.workloads.List, &pb.WorkloadServiceListRequest{})
	if err != nil {
		return all, err
	}
	nodes, err := read(ctx, c.nodes.List, &pb.NodeServiceListRequest{})
	if err != nil {
		return all, err
	}
	connectivity := map[string]pb.Connectivity{}
	for _, node := range nodes.GetNodes() {
		connectivity[node.GetName()] = node.GetConnectivity()
	}
	byName := map[string]*pb.Workload{}
	for _, workload := range workloads.GetWorkloads() {
		byName[workload.GetStack()+"/"+workload.GetName()] = workload
	}
	ended := true
	for _, id := range ids {
		one, err := c.job(ctx, id)
		if err != nil {
			return all, err
		}
		now := one.steps[0]
		workload := byName[now.name]
		node := workload.GetNode()
		switch {
		case now.tone == bad:
			now.advice = workload.GetAdvice()
		case now.tone != active:
		case connectivity[node] == pb.Connectivity_CONNECTIVITY_STALE, connectivity[node] == pb.Connectivity_CONNECTIVITY_UNREACHABLE:
			now.tone, now.text = quiet, node+" does not answer. The change waits until it connects."
			ended = ended && !waitForNodes
		case connectivity[node] == pb.Connectivity_CONNECTIVITY_SLEEPING:
			now.text, ended = "waking "+node, false
		default:
			now.text, ended = activity(workload, now.text), false
		}
		all.steps, all.err = append(all.steps, now), firstError(all.err, one.err)
		if !one.done {
			all.late = firstError(all.late, one.late)
		}
	}
	if ended {
		all.done = all.err == nil
		return all, nil
	}
	all.err = nil // the other jobs still run
	return all, nil
}

func firstError(first, second error) error {
	if first != nil {
		return first
	}
	return second
}

// activity says what the agent does now for a workload.
func activity(workload *pb.Workload, otherwise string) string {
	status := workload.GetStatus()
	if status.GetObservedGeneration() != workload.GetGeneration() {
		return "sent to " + workload.GetNode()
	}
	switch status.GetAction() {
	case "PULL":
		return "downloading the image"
	case "CREATE":
		return "creating the container"
	case "START":
		return "starting"
	case "STOP", "KILL":
		return "stopping"
	case "DELETE":
		return "removing the old container"
	case "WAIT":
		return sentence(status.GetReason(), status.GetDetail())
	}
	return otherwise
}
