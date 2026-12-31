package controller

import (
	"fmt"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

func (s backupService) protection(tx *store.Tx, caller caller, view *pb.StackBackups) (*pb.Protection, error) {
	p := &pb.Protection{}
	if view.Node == "" {
		p.Assessment = "Retained after removal"
		return p, nil
	}
	stack, err := tx.Stack(view.Stack)
	if err != nil {
		return nil, err
	}
	workloads, err := tx.Workloads(view.Stack)
	if err != nil {
		return nil, err
	}
	service := false
	for _, workload := range workloads {
		i := workload.Intent
		if i.Desired == model.DesiredRemoved {
			continue
		}
		p.Workloads = append(p.Workloads, i.Name)
		service = service || i.IsService()
	}
	if stack.Backup == nil {
		p.Assessment = "No backup policy"
		if len(view.Volumes) == 0 {
			p.Assessment = "No managed volumes"
		}
		return p, nil
	}
	k := stack.Backup.Keep
	p.Retention = fmt.Sprintf("%d daily, %d weekly, %d monthly", k.Daily, k.Weekly, k.Monthly)
	node, err := tx.Node(stack.NodeID)
	if err != nil {
		return nil, err
	}
	state := s.fleet.node(node.ID)
	switch {
	case !state.online():
		p.Assessment = "Node offline or unreachable"
	case s.checkHold(node) != nil:
		p.Assessment = "Resolve the recovery hold"
	case state.inMaintenance():
		p.Assessment = "Node in maintenance"
	case view.Running != 0 || view.Request != nil && view.Request.FinishedAt == nil:
		p.Assessment = "Operation pending"
	case len(view.Backups) == 0 || view.Backups[0].Target != view.Target:
		p.Assessment = "No latest point on this target"
	case !service || len(view.Volumes) == 0:
		p.Assessment = "No service with volumes to drill"
	default:
		p.CanDrill = caller.can(store.RoleOperator, node.ID, view.Stack)
		p.Assessment, p.Checked = assessPoint(view, time.Now())
	}
	return p, nil
}

func assessPoint(v *pb.StackBackups, now time.Time) (string, bool) {
	point := v.Backups[0]
	age := now.Sub(point.At.AsTime())
	switch {
	case v.Error != "":
		return "Backup error", false
	case age < 0 || age > staleBackup:
		return "Check backup age and clocks", false
	case len(v.ExcludedVolumes) > 0:
		return "Volumes excluded", false
	case slices.ContainsFunc(v.Volumes, func(name string) bool { return !slices.Contains(point.Volumes, name) }):
		return "Point lacks current volumes", false
	case v.Check == nil || point.Id == "" || v.Check.BackupId != point.Id:
		return "Latest point untested", false
	case v.Check.NoRoom:
		return "Free space or memory to drill", false
	case v.Check.Error != "":
		return "Drill failed", false
	case v.Check.At == nil || v.Check.At.AsTime().Before(point.At.AsTime()) || v.Check.At.AsTime().After(now):
		return "Check drill time", false
	}
	return "Latest point checked", true
}

func (s backupService) snapshotHealth() *pb.ControllerSnapshot {
	newest, err := s.snapshots.files.Newest()
	snapshot := &pb.ControllerSnapshot{Newest: wire.FromTime(newest)}
	switch age := time.Since(newest); {
	case err != nil:
		snapshot.Assessment = "Cannot read snapshot directory"
	case newest.IsZero():
		snapshot.Assessment = "No controller snapshot"
	case age < 0:
		snapshot.Assessment = "Check the controller clock"
	case age > snapshotMaximumAge:
		snapshot.Assessment = "Snapshot older than 24 hours"
	default:
		snapshot.Assessment = "Snapshot within 24 hours"
	}
	return snapshot
}
