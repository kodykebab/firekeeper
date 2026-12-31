package controller

import (
	"testing"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestStorageForecast(t *testing.T) {
	u := nodeUsage{disks: map[string][]freeSpace{"/": samplesOf(190, 40)}}
	mounts := []*pb.MountedFilesystem{{Directory: "/", TotalBytes: 1000 * gigabyte, FreeBytes: 120 * gigabyte}}
	now := monday.Add(168 * time.Hour)
	got := u.storageView(mounts, now)[0]
	if got.GetDaysLeft() != 3 || got.GetGrowthBytesPerDay() != 40*gigabyte || mounts[0].DaysLeft != nil {
		t.Fatal(got)
	}
	if u.storageView(mounts, now.Add(4*time.Hour))[0].DaysLeft != nil {
		t.Fatal("old history")
	}
	mounts[0].TotalBytes *= 2
	if u.storageView(mounts, now)[0].GrowthBytesPerDay != nil {
		t.Fatal("changed capacity")
	}
}
