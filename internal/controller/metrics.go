package controller

import (
	"context"
	"errors"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/metricstore"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/metrics"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	metricsFile        = "metrics.db"
	saveMetricsTimeout = 30 * time.Second
	maximumSamples     = 2_000
	defaultQueryTime   = time.Hour
)

// takeMetrics stores the samples of the agent. Their ages do not depend on the clock of the host.
func (s *agentSession) takeMetrics(message *pb.Metrics) error {
	if len(message.GetSamples()) > maximumSamples || len(message.GetSleeps()) > maximumSamples || len(message.GetWakes()) > maximumSamples {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("too many samples in one message"))
	}
	now := time.Now()
	for _, sleep := range message.GetSleeps() {
		s.metrics.AddSleep(s.node.ID, now.Add(-sleep.GetFromAge().AsDuration()), now.Add(-sleep.GetToAge().AsDuration()), now)
	}
	for _, wake := range message.GetWakes() {
		taken := metricstore.Wake{ID: wake.GetId(), WorkloadID: wake.GetWorkloadId(), At: now.Add(-wake.GetAge().AsDuration()), Took: wake.GetTook().AsDuration()}
		if err := s.metrics.AddWake(s.node.ID, taken, now); err != nil {
			s.log.Warn("a wake was refused", "node", s.node.Name, "error", err)
		}
	}
	for _, sample := range message.GetSamples() {
		at := now.Add(-sample.GetAge().AsDuration())
		var err error
		switch sample.GetResolution() {
		case pb.Resolution_RESOLUTION_TEN_SECONDS:
			if age := now.Sub(at); age >= 0 && age < time.Minute {
				err = s.metrics.AddLive(s.node.ID, at, sample.GetContent())
			}
		case pb.Resolution_RESOLUTION_MINUTE:
			err = s.metrics.AddMinute(s.node.ID, at, now, sample.GetContent())
		}
		if err != nil {
			// A closed session would only repeat the same sample.
			s.log.Warn("a sample was refused", "node", s.node.Name, "error", err)
		}
	}
	return nil
}

// saveMetrics writes the new metrics once per minute.
func (c *Controller) saveMetrics(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			saveContext, cancel := context.WithTimeout(ctx, saveMetricsTimeout)
			if err := c.metrics.Save(saveContext, time.Now()); err != nil && ctx.Err() == nil {
				c.log.Error("cannot save the metrics, the next minute tries again", "error", err)
			}
			cancel()
		}
	}
}

type metricsService struct{ *Controller }

// metricTarget is a node or a workload for which a caller can see metrics.
type metricTarget struct{ key, id, name string }

func (s metricsService) Query(ctx context.Context, request *connect.Request[pb.QueryRequest]) (*connect.Response[pb.QueryResponse], error) {
	var node store.Node
	var targets []metricTarget
	err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
		node, targets, err = s.metricTargets(ctx, tx, request.Msg)
		return err
	})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	query, err := metricsQuery(request.Msg, now)
	if err != nil {
		return nil, err
	}
	query.NodeID = node.ID
	for _, target := range targets {
		query.Targets = append(query.Targets, target.key)
	}
	result, err := s.metrics.Query(ctx, query, now)
	if errors.Is(err, metricstore.ErrTooLarge) {
		return nil, invalid("%v", err)
	}
	if err != nil {
		return nil, err
	}
	response := &pb.QueryResponse{}
	for _, series := range result {
		target := targets[slices.IndexFunc(targets, func(target metricTarget) bool { return target.key == series.Target })]
		view := &pb.Series{Metric: series.Name, Unit: metrics.Unit(series.Name), Node: node.Name, WorkloadId: target.id, Workload: target.name}
		for _, point := range series.Points {
			answer := &pb.Point{Time: wire.FromTime(point.At), GapReason: string(point.Gap)}
			if point.Gap == metrics.GapNone {
				answer.Value = &point.Value
			}
			view.Points = append(view.Points, answer)
		}
		response.Series = append(response.Series, view)
	}
	return connect.NewResponse(response), nil
}

func metricsQuery(request *pb.QueryRequest, now time.Time) (metricstore.Request, error) {
	query := metricstore.Request{Names: request.GetMetrics(), From: wire.ToTime(request.GetFrom()), To: wire.ToTime(request.GetTo())}
	for _, name := range query.Names {
		if metrics.Unit(name) == "" {
			return query, invalid("there is no metric %q", name)
		}
	}
	if query.To.IsZero() || query.To.After(now) {
		query.To = now
	}
	if query.From.IsZero() {
		query.From = query.To.Add(-defaultQueryTime)
	}
	if !query.From.Before(query.To) {
		return query, invalid("the start of the time must be before its end")
	}
	switch length := query.To.Sub(query.From); request.GetResolution() {
	case pb.Resolution_RESOLUTION_TEN_SECONDS:
		query.Step = metricstore.TenSeconds
	case pb.Resolution_RESOLUTION_MINUTE:
		query.Step = metricstore.Minute
	case pb.Resolution_RESOLUTION_HOUR:
		query.Step = metricstore.Hour
	default:
		switch {
		case now.Sub(query.From) <= time.Hour:
			query.Step = metricstore.TenSeconds
		case length <= 24*time.Hour && now.Sub(query.From) <= 7*24*time.Hour:
			query.Step = metricstore.Minute
		default:
			query.Step = metricstore.Hour
		}
	}
	return query, nil
}

// metricTargets resolves the request to what the caller can see.
func (c *Controller) metricTargets(ctx context.Context, tx *store.Tx, request *pb.QueryRequest) (store.Node, []metricTarget, error) {
	if id := request.GetWorkloadId(); id != "" {
		workload, node, err := c.workload(ctx, tx, id, store.RoleViewer)
		if err == nil {
			return node, []metricTarget{{id, id, workload.Intent.Stack + "/" + workload.Intent.Name}}, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return node, nil, err
		}
		observed, node, err := c.findObserved(ctx, tx, id, store.RoleViewer)
		return node, []metricTarget{{observed.Workload.Key, id, observed.Workload.Name}}, err
	}
	node, err := tx.Node(request.GetNode())
	if err != nil {
		return node, nil, err
	}
	if err := callerOf(ctx).require(store.RoleViewer, node.ID, ""); err != nil {
		return node, nil, err
	}
	targets := []metricTarget{{key: metrics.Node}}
	if !request.GetWithWorkloads() {
		return node, targets, nil
	}
	workloads, err := tx.NodeWorkloads(node.ID)
	if err != nil {
		return node, nil, err
	}
	for _, workload := range workloads {
		targets = append(targets, metricTarget{workload.Intent.WorkloadID, workload.Intent.WorkloadID, workload.Intent.Stack + "/" + workload.Intent.Name})
	}
	observed, err := tx.Observed(node.ID)
	for _, workload := range observed {
		targets = append(targets, metricTarget{workload.Workload.Key, workload.ID, workload.Workload.Name})
	}
	return node, targets, err
}
