package controller

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"path"
	"slices"

	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	gigabyte          = 1e9
	smallestDiskShare = 0.01 // of the disk each week, because less is only noise
	// fullSoonDays is when the user gets a message, and roomDays is when the same disk can cause another one.
	fullSoonDays = 7
	roomDays     = 14
	// A disk below one of these is nearly full.
	leastFreeShare = 0.1
	leastFreeBytes = 10 * gigabyte
	// diskFindings begin with this.
	diskPrefix = "disk/"
)

// diskForecast is the present state of a disk and its next days.
type diskForecast struct {
	directory   string
	free, total float64
	// measured is false without enough hours for a forecast.
	measured bool
	// daysLeft is infinite for a disk that does not fill up.
	daysLeft float64
}

// forecastDisks compares the first and the last day of the week.
func forecastDisks(disks map[string][]freeSpace) []diskForecast {
	var found []diskForecast
	for directory, samples := range disks {
		newest := samples[len(samples)-1]
		disk := diskForecast{directory: directory, free: newest.free, total: newest.total, daysLeft: math.Inf(1)}
		if disk.measured = len(samples) >= recordedHours; disk.measured {
			lostPerDay := dailyGrowth(samples)
			if lostPerDay*7 >= smallestDiskShare*newest.total {
				disk.daysLeft = newest.free / lostPerDay
			}
		}
		found = append(found, disk)
	}
	slices.SortFunc(found, func(a, b diskForecast) int { return cmp.Compare(a.directory, b.directory) })
	return found
}

func dailyGrowth(samples []freeSpace) float64 {
	first, last := averageFree(samples[:24]), averageFree(samples[len(samples)-24:])
	return (first.free - last.free) / (last.at.Sub(first.at).Hours() / 24)
}

func averageFree(samples []freeSpace) freeSpace {
	result := freeSpace{at: samples[0].at.Add(samples[len(samples)-1].at.Sub(samples[0].at) / 2), total: samples[0].total}
	for _, sample := range samples {
		result.free += sample.free / float64(len(samples))
	}
	return result
}

// diskProblem says why a node has too little room for one more stack, or nothing. It looks at the disks of the system and
// of the volumes only, because a disk with films can be full on purpose.
func (c *Controller) diskProblem(ctx context.Context, node store.Node, rules model.Placement) (string, error) {
	usage, err := c.usageOf(ctx, node.ID, time.Now())
	if err != nil {
		return "", err
	}
	disks := forecastDisks(usage.disks)
	_, loc := storageLocation(node, rules)
	mount := loc.Mount
	if mount == "" {
		mount = diskOf(loc.Directory, disks)
	}
	for _, directory := range []string{mount, "/"} {
		index := slices.IndexFunc(disks, func(disk diskForecast) bool { return disk.directory == directory })
		if index < 0 {
			continue
		}
		disk := disks[index]
		switch {
		case disk.free < leastFreeBytes, disk.free < leastFreeShare*disk.total:
			return fmt.Sprintf("the disk of %s on %s has only %.0f GB free", directory, node.Name, disk.free/gigabyte), nil
		case disk.daysLeft <= fullSoonDays:
			return fmt.Sprintf("the disk of %s on %s is full in about %d days", directory, node.Name, int(math.Ceil(disk.daysLeft))), nil
		}
	}
	return "", nil
}

// diskOf returns the mount point that holds a directory.
func diskOf(directory string, disks []diskForecast) string {
	for directory = path.Clean("/" + directory); directory != "/"; directory = path.Dir(directory) {
		if slices.ContainsFunc(disks, func(disk diskForecast) bool { return disk.directory == directory }) {
			break
		}
	}
	return directory
}

func (c *Controller) diskFindings(ctx context.Context, now time.Time) ([]finding, error) {
	var nodes []store.Node
	err := c.store.Read(ctx, func(tx *store.Tx) (err error) {
		nodes, err = tx.Nodes()
		return err
	})
	if err != nil {
		return nil, err
	}
	var findings []finding
	for _, node := range nodes {
		usage, err := c.usageOf(ctx, node.ID, now)
		if err != nil {
			return nil, err
		}
		for _, disk := range forecastDisks(usage.disks) {
			findings = append(findings, diskFinding(node, disk))
		}
	}
	return findings, nil
}

func diskFinding(node store.Node, disk diskForecast) finding {
	found := finding{category: "storage", warning: true, id: diskPrefix + node.ID + disk.directory, problem: model.Problem{Name: "The disk of " + disk.directory + " on " + node.Name, Node: node.Name}}
	switch {
	case !disk.measured:
	case disk.daysLeft <= fullSoonDays:
		found.condition, found.problem.Text = conditionBad, fmt.Sprintf("is full in about %d days", int(math.Ceil(disk.daysLeft)))
	case disk.daysLeft > roomDays:
		found.condition = conditionGood
	}
	return found
}
