// Package metrics holds the samples that the agent takes and the controller keeps. It does no I/O.
package metrics

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Node is the target of the metrics of the host itself. Every other target is a workload ID.
const Node = ""

// Directories is a separate target so disk usage does not displace host metrics.
const Directories = ":directories"

// DirectoryKey keeps full host paths out of metric frames.
func DirectoryKey(directory string) string {
	sum := sha256.Sum256([]byte(directory))
	return hex.EncodeToString(sum[:16])
}

// Asleep and Awake count the seconds of a workload that may sleep when nobody uses it.
const (
	Asleep = "idle.asleep"
	Awake  = "idle.awake"
)

// Interval is the time between two samples.
const Interval = 10 * time.Second

// Gap says why a value is missing. A missing value is never zero.
type Gap string

const (
	GapNone         Gap = ""
	GapAsleep       Gap = "ASLEEP"        // the host slept
	GapOffline      Gap = "OFFLINE"       // the controller had no contact
	GapNotRecorded  Gap = "NOT_RECORDED"  // the controller was off, or the detail is no longer kept
	GapNotSupported Gap = "NOT_SUPPORTED" // the host or the runtime has no such value
	GapNotRunning   Gap = "NOT_RUNNING"   // the workload did not run
	GapNewBaseline  Gap = "NEW_BASELINE"  // a counter started again, so no rate exists yet
	GapReadFailed   Gap = "READ_FAILED"
)

// Reading is one value, or the reason why it is missing.
type Reading struct {
	Value float64
	Gap   Gap
}

// Set holds the readings of one target by metric name.
type Set map[string]Reading

// Frame holds the sets of all targets of one node at one time.
type Frame map[string]Set

// Value returns a reading with a value. A value that is not a number is a failed read.
func Value(value float64) Reading {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return Reading{Gap: GapReadFailed}
	}
	return Reading{Value: value}
}

// Missing returns a reading without a value.
func Missing(gap Gap) Reading { return Reading{Gap: gap} }

// MarshalJSON writes a number, or the gap as a string.
func (r Reading) MarshalJSON() ([]byte, error) {
	if r.Gap != GapNone {
		return json.Marshal(string(r.Gap))
	}
	return strconv.AppendFloat(nil, r.Value, 'g', 7, 64), nil
}

// UnmarshalJSON reads the result of MarshalJSON.
func (r *Reading) UnmarshalJSON(content []byte) error {
	*r = Reading{}
	if len(content) > 0 && content[0] == '"' {
		var gap string
		if err := json.Unmarshal(content, &gap); err != nil {
			return err
		}
		if gap == "" {
			return fmt.Errorf("a missing value needs a reason")
		}
		r.Gap = Gap(gap)
		return nil
	}
	return json.Unmarshal(content, &r.Value)
}

// units by metric name. A name can end with an instance, such as "disk.free:/srv".
var units = map[string]string{
	"cpu.user": "percent", "cpu.system": "percent", "cpu.iowait": "percent", "cpu.core": "percent", "cpu.load": "processes",
	"cpu.use": "percent", "cpu.throttled": "percent",
	"memory.total": "bytes", "memory.used": "bytes", "memory.available": "bytes", "memory.cache": "bytes", "memory.peak": "bytes", "memory.kills": "count",
	"swap.used": "bytes", "zram.ratio": "ratio",
	"pressure.cpu": "percent", "pressure.memory": "percent", "pressure.io": "percent",
	"disk.read": "bytes/s", "disk.write": "bytes/s", "disk.operations": "operations/s", "disk.busy": "percent", "disk.free": "bytes", "disk.total": "bytes",
	"network.receive": "bytes/s", "network.transmit": "bytes/s", "processes": "count",
	"gpu.use": "percent", "gpu.memory": "bytes", "gpu.temperature": "celsius", "gpu.power": "watts",
	"battery.level": "percent", "battery.power": "watts",
	Asleep: "seconds", Awake: "seconds",
}

// Unit returns the unit of a metric, or "" for an unknown one.
func Unit(name string) string {
	base, _, _ := strings.Cut(name, ":")
	return units[base]
}

// highest marks the metrics whose average over time would hide the point of the metric.
var highest = map[string]bool{"memory.peak": true, "memory.kills": true}

// summed marks the metrics that count a time, so a longer period has a higher value.
var summed = map[string]bool{Asleep: true, Awake: true}
