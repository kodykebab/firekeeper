package controller

import (
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/model"
)

// samplesOf returns a week of a disk with 1000 GB.
func samplesOf(free, lostPerDay float64) (samples []freeSpace) {
	for hour := range 168 {
		samples = append(samples, freeSpace{monday.Add(time.Duration(hour) * time.Hour), (free + lostPerDay*float64(167-hour)/24) * gigabyte, 1000 * gigabyte})
	}
	return samples
}

func TestDiskProblem(t *testing.T) {
	const roomy, tight = 500.0, 90.0
	tests := map[string]struct {
		disks map[string][]freeSpace
		want  string
	}{
		"nothing known":           {nil, ""},
		"enough room":             {map[string][]freeSpace{"/": samplesOf(roomy, 0)}, ""},
		"the system is full":      {map[string][]freeSpace{"/": samplesOf(tight, 0)}, "the disk of / on arch has only 90 GB free"},
		"the volumes are full":    {map[string][]freeSpace{"/": samplesOf(roomy, 0), "/srv": samplesOf(tight, 0)}, "the disk of /srv on arch has only 90 GB free"},
		"the volumes fill up":     {map[string][]freeSpace{"/": samplesOf(roomy, 0), "/srv": samplesOf(190, 40)}, "the disk of /srv on arch is full in about 5 days"},
		"only the films are full": {map[string][]freeSpace{"/": samplesOf(roomy, 0), "/films": samplesOf(1, 0), "/srv/fire": samplesOf(1, 0)}, ""},
	}
	for name, test := range tests {
		c := &Controller{}
		c.usage.nodes, c.usage.readAt = map[string]nodeUsage{"n-1": {disks: test.disks}}, map[string]time.Time{"n-1": time.Now()}
		node := store.Node{ID: "n-1", Name: "arch", Information: store.NodeInformation{VolumeDirectory: "/srv/firekeeper/volumes"}}
		if got, err := c.diskProblem(t.Context(), node, model.Placement{}); err != nil || got != test.want {
			t.Errorf("%s: %q, %v, want %q", name, got, err, test.want)
		}
	}
}

func TestDiskFinding(t *testing.T) {
	for lostPerDay, want := range map[float64]condition{0: conditionGood, 20: conditionGood, 45: conditionUnknown, 100: conditionBad, -50: conditionGood} {
		disk := forecastDisks(map[string][]freeSpace{"/": samplesOf(500, lostPerDay)})[0]
		if found := diskFinding(store.Node{ID: "n-1", Name: "arch"}, disk); found.condition != want {
			t.Errorf("%g GB each day: %+v, %+v", lostPerDay, disk, found)
		}
	}
	short := forecastDisks(map[string][]freeSpace{"/": samplesOf(1, 100)[:30]})[0]
	if found := diskFinding(store.Node{}, short); found.condition != conditionUnknown {
		t.Errorf("a day of samples: %+v", found)
	}
}
