package controller

import (
	"testing"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/metrics"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestStorageVolumes(t *testing.T) {
	now := monday.Add(168 * time.Hour)
	volume := &pb.VolumeUsage{Stack: "notes", Volume: "data", Directory: "/notes/data", Origin: "Managed", Workloads: []string{"web", "jobs"}}
	node := &pb.NodeStorage{Volumes: []*pb.VolumeUsage{volume, {Stack: "notes", Volume: "unknown", Workloads: []string{"jobs"}}}}
	var usage nodeUsage
	for i := range 168 {
		usage.add(monday.Add(time.Duration(i)*time.Hour), metrics.Frame{metrics.Directories: {metrics.DirectoryKey(volume.Directory): metrics.Value(float64(i) * 1e6)}})
	}
	size := int64(170e6)
	found := discovery{at: now, directories: []*pb.DirectoryUsage{
		{Directory: volume.Directory, AllocatedBytes: &size, SampleAge: durationpb.New(0)},
		{Directory: "/old/photos", AllocatedBytes: &size, SampleAge: durationpb.New(16 * time.Minute)},
	}}
	usage.measureVolumes(node, found, now)
	if len(node.Volumes) != 3 || !node.Volumes[2].Retained || node.Volumes[2].AllocatedBytes != nil || volume.GetGrowthBytesPerDay() != 24e6 {
		t.Fatal(node)
	}
	totals := storageTotals(node.Volumes)
	if len(totals) != 3 || totals[0].AllocatedBytes != size || !totals[0].Incomplete || totals[1].Incomplete || !totals[2].Incomplete {
		t.Fatal(totals)
	}
}
