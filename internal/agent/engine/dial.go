package engine

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Dial connects to a TCP port of a running workload. It never reaches the host or another machine.
func (e *Engine) Dial(ctx context.Context, workloadID string, port uint16) (net.Conn, error) {
	workloads, err := e.store.Workloads(ctx)
	if err != nil {
		return nil, err
	}
	statuses, _ := e.Statuses()
	for _, workload := range workloads {
		if workload.Intent.WorkloadID != workloadID {
			continue
		}
		status := statuses[workloadID]
		if status.State != model.ObservedRunning {
			return nil, fmt.Errorf("the workload does not run, its state is %q", status.State)
		}
		return e.dialer(workload.Intent)(ctx, status.Instance.RuntimeID, port)
	}
	return nil, errors.New("this node has no such workload")
}
