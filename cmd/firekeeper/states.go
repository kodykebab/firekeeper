package main

import (
	"strings"
	"unicode"
	"unicode/utf8"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

var (
	summaryTones = map[pb.Summary]tone{
		pb.Summary_SUMMARY_RUNNING: good, pb.Summary_SUMMARY_READY: good,
		pb.Summary_SUMMARY_WORKING: active, pb.Summary_SUMMARY_WAITING: active,
		pb.Summary_SUMMARY_UNHEALTHY: warning, pb.Summary_SUMMARY_UNKNOWN: warning,
		pb.Summary_SUMMARY_BLOCKED: bad, pb.Summary_SUMMARY_FAILED: bad,
	}
	connectivityTones = map[pb.Connectivity]tone{
		pb.Connectivity_CONNECTIVITY_ONLINE: good, pb.Connectivity_CONNECTIVITY_RECOVERING: active,
		pb.Connectivity_CONNECTIVITY_STALE: warning, pb.Connectivity_CONNECTIVITY_UNREACHABLE: bad,
	}
	jobTones = map[pb.JobState]tone{
		pb.JobState_JOB_STATE_WAITING: active, pb.JobState_JOB_STATE_RUNNING: active, pb.JobState_JOB_STATE_SUCCEEDED: good,
		pb.JobState_JOB_STATE_BLOCKED: bad, pb.JobState_JOB_STATE_FAILED: bad,
	}
	deployTones = map[pb.DeployState]tone{
		pb.DeployState_DEPLOY_STATE_RUNNING: active, pb.DeployState_DEPLOY_STATE_FAILED: bad, pb.DeployState_DEPLOY_STATE_INTERRUPTED: warning,
	}
	updateTones = map[pb.UpdateState]tone{
		pb.UpdateState_UPDATE_STATE_SCHEDULED: active, pb.UpdateState_UPDATE_STATE_CANCELED: warning,
		pb.UpdateState_UPDATE_STATE_AVAILABLE: warning, pb.UpdateState_UPDATE_STATE_BACKING_UP: active, pb.UpdateState_UPDATE_STATE_STARTING: active,
		pb.UpdateState_UPDATE_STATE_RETURNING: active, pb.UpdateState_UPDATE_STATE_SUCCEEDED: good, pb.UpdateState_UPDATE_STATE_FAILED: bad,
	}
	changeTones = map[pb.PlannedChange]tone{
		pb.PlannedChange_PLANNED_CHANGE_CREATE: good, pb.PlannedChange_PLANNED_CHANGE_UPDATE: active,
	}
	severityTones = map[string]tone{"warning": warning, "error": bad}
)

func markWorkload(workload *pb.Workload) string {
	return mark(summaryTones[workload.GetSummary()], state(workload))
}

func markNode(node *pb.Node) string {
	as := connectivityTones[node.GetConnectivity()]
	if !node.GetApproved() || node.GetRefusedMachine() != "" && as != good {
		as = warning
	}
	return mark(as, nodeState(node))
}

// sentence explains a reason. The code of the reason is only for a reason without a detail.
func sentence(code, detail string) string {
	text := detail
	if text == "" {
		text = strings.ToLower(strings.ReplaceAll(code, "_", " "))
	}
	if text == "" {
		return ""
	}
	first, size := utf8.DecodeRuneInString(text)
	text = string(unicode.ToUpper(first)) + text[size:]
	if !strings.ContainsAny(text[len(text)-1:], ".!?") {
		text += "."
	}
	return text
}
