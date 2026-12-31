package controller

import (
	"context"
	"math"
	"time"

	"connectrpc.com/connect"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func (s metricsService) ListStorage(ctx context.Context, _ *connect.Request[pb.ListStorageRequest]) (*connect.Response[pb.ListStorageResponse], error) {
	var nodes []store.Node
	var owners map[string][]*pb.VolumeUsage
	if err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
		nodes, err = tx.Nodes()
		if err == nil {
			owners, err = s.volumeOwners(ctx, tx)
		}
		return err
	}); err != nil {
		return nil, err
	}
	result := &pb.ListStorageResponse{}
	for _, node := range nodes {
		if !node.Approved || !callerOf(ctx).can(store.RoleViewer, node.ID, "") {
			continue
		}
		found, fresh := s.inventoryOf(node.ID)
		row := &pb.NodeStorage{Locations: storageLocations(node), Volumes: owners[node.ID], Node: node.Name, VolumeDirectory: node.Information.VolumeDirectory, Fresh: fresh}
		result.Nodes = append(result.Nodes, row)
		if !fresh {
			row.Totals = storageTotals(row.Volumes)
			continue
		}
		row.Devices = found.devices
		now := time.Now()
		usage, err := s.usageOf(ctx, node.ID, now)
		if err != nil {
			return nil, err
		}
		row.Mounts = usage.storageView(found.mounts, now)
		usage.measureVolumes(row, found, now)
		row.Totals = storageTotals(row.Volumes)
	}
	return connect.NewResponse(result), nil
}

// storageView joins current readings to recent history of the same capacity.
func (u nodeUsage) storageView(mounts []*pb.MountedFilesystem, now time.Time) []*pb.MountedFilesystem {
	var rows []*pb.MountedFilesystem
	for _, m := range mounts {
		row := &pb.MountedFilesystem{Source: m.Source, Device: m.Device, Filesystem: m.Filesystem, Directory: m.Directory, TotalBytes: m.TotalBytes, FreeBytes: m.FreeBytes, ReadOnly: m.ReadOnly}
		rows = append(rows, row)
		samples := u.disks[m.Directory]
		if m.TotalBytes <= 0 || len(samples) < recordedHours || now.Sub(samples[len(samples)-1].at) > 3*time.Hour {
			continue
		}
		same := true
		for _, sample := range samples {
			// Metric frames keep seven significant digits. Allow one part per million.
			if math.Abs(sample.total-float64(m.TotalBytes)) > float64(m.TotalBytes)*1e-6 {
				same = false
				break
			}
		}
		if !same {
			continue
		}
		rate := dailyGrowth(samples)
		growth := int64(math.Round(rate))
		row.GrowthBytesPerDay = &growth
		if rate*7 >= smallestDiskShare*float64(m.TotalBytes) {
			days := int64(math.Ceil(float64(m.FreeBytes) / rate))
			row.DaysLeft = &days
		}
	}
	return rows
}
