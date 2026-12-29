package model

import (
	"net/url"
	"slices"
	"strings"
	"time"
)

const maximumCalls = 16

// Call is a request that the agent sends to a workload at set times.
type Call struct {
	Path string `json:"path"`
	Port uint16 `json:"port"`
	// Schedule is a cron expression in the local time of the node.
	Schedule string `json:"schedule"`
	// Timeout is how long the answer can take, with the time to wake the workload.
	Timeout Duration `json:"timeout"`
}

// CallProblem returns why the workload cannot have its calls, or "".
func (i Intent) CallProblem() string {
	if len(i.Calls) > maximumCalls {
		return "a workload can have 16 calls"
	}
	for index, call := range i.Calls {
		address, err := url.Parse(call.Path)
		switch {
		case !strings.HasPrefix(call.Path, "/") || strings.ContainsAny(call.Path, "?#") || err != nil || address.Host != "":
			return "the path of a call must start with one / and have no query"
		case call.Port == 0:
			return "the call of " + call.Path + " needs a port, because the workload has no route"
		case call.Timeout <= 0:
			return "the timeout of a call must be positive"
		case call.Schedule == "":
			return "the call of " + call.Path + " needs a schedule"
		}
		if problem := scheduleProblem(call.Schedule); problem != "" {
			return problem
		}
		if slices.ContainsFunc(i.Calls[:index], func(other Call) bool { return other.Path == call.Path && other.Schedule == call.Schedule }) {
			return "the call of " + call.Path + " is listed twice"
		}
	}
	return ""
}

// CallStatus is what the agent reports about one call.
type CallStatus struct {
	Path     string `json:"path"`
	Schedule string `json:"schedule"`
	// NextAt is zero while the workload is stopped.
	NextAt time.Time `json:"next_at,omitzero"`
	// MissedAt is the last time without a call, because the node was off or the call before was not over.
	MissedAt time.Time `json:"missed_at,omitzero"`
	// Last is the zero value before the first call ends.
	Last TaskRun `json:"last,omitzero"`
}
