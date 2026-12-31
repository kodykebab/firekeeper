package controller

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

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
func (s backupService) recoveryHosts(tx *store.Tx, report *pb.ListBackupsResponse) error {
	nodes, err := tx.Nodes()
	if err != nil {
		return err
	}
	for _, node := range nodes {
		if !node.Approved {
			continue
		}
		roles, err := s.fixedRoles(tx, node, nodes)
		if err != nil {
			return err
		}
		state := s.fleet.node(node.ID)
		report.Hosts = append(report.Hosts, &pb.RecoveryHost{Node: node.Name, Roles: roles, Ready: state.online() && len(state.reasons) == 0 && s.checkHold(node) == nil, SnapshotAt: wire.FromTime(state.snapshotAt)})
	}
	return nil
}

// recoveryGuide includes only names, dates, fixed role descriptions and counts.
// Backup errors, requests, configuration and manifests can contain private data.
func recoveryGuide(report *pb.ListBackupsResponse) string {
	stamp := func(t *timestamppb.Timestamp) string {
		if t == nil {
			return "none reported"
		}
		return t.AsTime().UTC().Format(time.RFC3339)
	}
	var b strings.Builder
	fmt.Fprintln(&b, "Firekeeper recovery plan |", time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintln(&b, "Keep this inventory private. Refresh it after changes. Store the recovery key separately.")
	fmt.Fprintln(&b, "\nController snapshot:", stamp(report.Snapshot.Newest))
	for _, h := range report.Hosts {
		fmt.Fprintf(&b, "- %s | snapshot %s\n", h.Node, stamp(h.SnapshotAt))
		for _, role := range h.Roles {
			fmt.Fprintln(&b, "  Review:", role)
		}
	}
	fmt.Fprintln(&b, "\nStacks | host | latest point and target | points")
	for _, s := range report.Stacks {
		host := "removed"
		if s.Node != "" {
			host = s.Node
		}
		latest := "no known point"
		if len(s.Backups) > 0 {
			latest = stamp(s.Backups[0].At) + " on " + s.Backups[0].Target
		}
		fmt.Fprintf(&b, "- %s | %s | %s | %d\n", s.Stack, host, latest, len(s.Backups))
	}
	b.WriteString(`
Lost controller
1. Isolate the old controller permanently. Select the newest surviving encrypted snapshot.
   On a node run sudo firekeeper-agent snapshot export controller.age
   With only a backup target, look inside each stack repository for firekeeper-snapshot or firekeeper-snapshot.f.
2. Install the CLI and controller on the replacement. Copy the snapshot there.
   Run sudo fk controller restore controller.age and enter the recovery key at the prompt.
   Changes after the snapshot can be lost. Keep only one controller running.
3. Run sudo systemctl enable --now firekeeper-controller and check fk node list
   Reconnect devices with fk controller address ADDRESS:7443
   For each recovery hold, inspect fk node recover NODE before choosing which copy to keep.

Lost host
1. Keep the host off. Review fk recovery --lost NODE and replace lost infrastructure roles first.
   Locate surviving backup disks. Reattach directory targets before removing a host.
   Without a surviving point, recover from an independent copy. VM disks require separate backups.
2. Only after isolation and review, an admin may declare permanent loss with fk node remove NODE --lost
   This forgets the host and its stacks. Never let the old copies run again.
3. Choose a point with fk backup show STACK and a ready replacement with fk node list
   Verify target access and free space. Create a new empty directory on the replacement:
   sudo install -d -o firekeeper -m 700 /srv/restored/STACK
   fk backup restore STACK ID --node DESTINATION --directory /srv/restored/STACK --wait
4. Inspect files, dumps, secrets, routes and manifest.yaml. Copy the manifest to your admin device.
   Review fk diff -f manifest.yaml before fk apply -f manifest.yaml
   Verify the app and its data, then take a fresh backup and run fk backup check STACK
`)
	return b.String()
}
