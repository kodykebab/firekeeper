package controller

import (
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/wire"
	"strings"
	"testing"
	"time"
)

func TestRecoveryGuide(t *testing.T) {
	report := &pb.ListBackupsResponse{Snapshot: &pb.ControllerSnapshot{}, Stacks: []*pb.StackBackups{{
		Stack: "photos", Node: "studio", Error: "private details", Request: &pb.BackupRequest{Actor: "private name", Directory: "/private/path"},
		Check: &pb.BackupCheck{Error: "private response"}, Backups: []*pb.Backup{{Target: "disk", Id: "private-id"}},
	}}}
	text := recoveryGuide(report)
	if strings.Contains(text, "private ") || strings.Contains(text, "/private/") || strings.Contains(text, "private-id") || !strings.Contains(text, "photos | studio | none reported on disk") {
		t.Fatal("unexpected guide content")
	}
}

func TestRecoveryEvidence(t *testing.T) {
	now := time.Now()
	for name, change := range map[string]func(*pb.StackBackups){
		"current":        nil,
		"old drill":      func(v *pb.StackBackups) { v.Check.BackupId = "before" },
		"missing volume": func(v *pb.StackBackups) { v.Volumes = append(v.Volumes, "other") },
		"failed":         func(v *pb.StackBackups) { v.Check.Error = "failed" },
		"no space":       func(v *pb.StackBackups) { v.Check.NoRoom = true },
		"stale":          func(v *pb.StackBackups) { v.Backups[0].At = wire.FromTime(now.Add(-49 * time.Hour)) },
		"future":         func(v *pb.StackBackups) { v.Check.At = wire.FromTime(now.Add(time.Hour)) },
		"excluded":       func(v *pb.StackBackups) { v.ExcludedVolumes = []string{"cache"} },
	} {
		v := &pb.StackBackups{Volumes: []string{"db"}, Backups: []*pb.Backup{{Id: "one", At: wire.FromTime(now.Add(-time.Hour)), Volumes: []string{"db"}}}, Check: &pb.BackupCheck{At: wire.FromTime(now), BackupId: "one"}}
		if change != nil {
			change(v)
		}
		if reason, ok := assessPoint(v, now); ok != (change == nil) || reason == "" {
			t.Errorf("%s: %s %v", name, reason, ok)
		}
	}
}
