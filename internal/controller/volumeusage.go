package controller

import (
	"context"
	"math"
	"path"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/metrics"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

// volumeOwners resolves directories against one snapshot of the stack and move records.
func (c *Controller) volumeOwners(ctx context.Context, tx *store.Tx) (map[string][]*pb.VolumeUsage, error) {
	result := map[string][]*pb.VolumeUsage{}
	names, err := tx.StackNames()
	if err != nil {
		return nil, err
	}
	repositories, err := tx.BackupRepositories()
	if err != nil {
		return nil, err
	}
	targets, err := c.backupTargets(tx)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		stack, err := tx.Stack(name)
		if err != nil {
			return nil, err
		}
		if len(stack.Volumes) == 0 || !callerOf(ctx).can(store.RoleViewer, stack.NodeID, "") {
			continue
		}
		workloads, err := tx.Workloads(name)
		if err != nil {
			return nil, err
		}
		for _, v := range stack.Volumes {
			row := &pb.VolumeUsage{Stack: name, Volume: v.Name, Directory: v.Place(), Origin: "Managed", Protection: "No backup policy"}
			switch {
			case v.Preview:
				row.Origin = "Preview"
			case !v.Managed:
				row.Origin = "External"
			}
			for _, w := range workloads {
				if slices.ContainsFunc(w.Intent.Volumes, func(m model.Volume) bool { return m.Name == v.Name }) {
					row.Workloads = append(row.Workloads, w.Intent.Name)
				}
			}
			if policy := stack.Backup; policy != nil {
				row.Target = policy.Target
				row.Protection = volumeCoverage(name, v.Name, policy, repositories)
				if dest := targets[policy.Target].Directory; dest != nil && dest.NodeID == stack.NodeID {
					row.SameHost = true
					row.SameFilesystem = dest.FilesystemUUID != "" && dest.FilesystemUUID == v.FilesystemUUID
				}
			}
			result[stack.NodeID] = append(result[stack.NodeID], row)
		}
	}
	moves, err := tx.Moves()
	if err != nil {
		return nil, err
	}
	for _, move := range moves {
		if !move.Finished() {
			continue
		}
		id, volumes, origin := move.To, move.Volumes, "Destination of failed move"
		if move.Step == store.MoveSuccess {
			id, volumes, origin = move.From, move.OldVolumes, "Previous host after move"
		}
		if !callerOf(ctx).can(store.RoleViewer, id, "") {
			continue
		}
		for _, v := range volumes {
			if slices.ContainsFunc(result[id], func(r *pb.VolumeUsage) bool { return r.Directory == v.Place() }) {
				continue
			}
			result[id] = append(result[id], &pb.VolumeUsage{Stack: move.Stack, Volume: v.Name, Directory: v.Place(), Origin: origin, Retained: true})
		}
	}
	return result, nil
}

func volumeCoverage(stack, volume string, policy *model.BackupPolicy, repositories []store.BackupRepository) string {
	if slices.Contains(policy.Exclude, volume) {
		return "Excluded"
	}
	for _, repo := range repositories {
		if repo.Stack != stack || repo.Target != policy.Target {
			continue
		}
		status := repo.Status
		if status.Error != "" {
			return "Backup error"
		}
		if len(status.Backups) == 0 {
			break
		}
		newest := status.Backups[0]
		if !slices.Contains(newest.Volumes, volume) {
			return "Missing from latest backup"
		}
		if check := status.Check; check != nil && check.BackupID == newest.ID {
			if check.NoRoom {
				return "Check needs space"
			}
			if check.Error != "" {
				return "Check failed"
			}
			return "Latest backup checked"
		}
		return "Latest backup unchecked"
	}
	return "No completed backup"
}

func (u nodeUsage) measureVolumes(node *pb.NodeStorage, found discovery, now time.Time) {
	node.TruncatedDirectories = found.truncatedDirectories
	byPath := map[string][]*pb.VolumeUsage{}
	for _, v := range node.Volumes {
		byPath[v.Directory] = append(byPath[v.Directory], v)
	}
	for _, d := range found.directories {
		rows := byPath[d.Directory]
		if len(rows) == 0 {
			row := &pb.VolumeUsage{Directory: d.Directory, Stack: path.Base(path.Dir(d.Directory)), Volume: path.Base(d.Directory), Origin: "No current stack reference", Retained: true}
			rows = []*pb.VolumeUsage{row}
			node.Volumes = append(node.Volumes, row)
		}
		age := d.SampleAge.AsDuration()
		if d.AllocatedBytes == nil || d.GetAllocatedBytes() < 0 || d.SampleAge == nil || age < 0 || age+now.Sub(found.at) > 15*time.Minute {
			continue
		}
		for _, row := range rows {
			if row.Origin == "External" || row.Origin == "Preview" {
				continue
			}
			row.AllocatedBytes = d.AllocatedBytes
			row.MeasuredAt = wire.FromTime(found.at.Add(-age))
			samples := u.directories[metrics.DirectoryKey(d.Directory)]
			if len(samples) >= recordedHours && now.Sub(samples[len(samples)-1].at) <= 3*time.Hour {
				growth := int64(math.Round(dailyGrowth(samples)))
				row.GrowthBytesPerDay = &growth
			}
		}
	}
}

// A shared volume counts once per stack and once for each app that mounts it.
func storageTotals(volumes []*pb.VolumeUsage) []*pb.StorageTotal {
	totals := map[string]*pb.StorageTotal{}
	var result []*pb.StorageTotal
	for _, v := range volumes {
		if v.Retained {
			continue
		}
		for _, name := range append([]string{""}, v.Workloads...) {
			key := v.Stack + "/" + name
			total := totals[key]
			if total == nil {
				total = &pb.StorageTotal{Stack: v.Stack, Workload: name}
				totals[key] = total
				result = append(result, total)
			}
			total.AllocatedBytes += v.GetAllocatedBytes()
			if v.AllocatedBytes == nil {
				total.Incomplete = true
			}
		}
	}
	return result
}
