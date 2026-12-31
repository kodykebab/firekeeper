package observe

import (
	"github.com/kodykebab/firekeeper/internal/metrics"
	"testing"
	"time"
)

func TestDirectoryHistory(t *testing.T) {
	at := time.Now().Truncate(time.Minute)
	o := &Observer{}
	size := int64(1024)
	o.inventory.Directories = []DirectoryUsage{{Directory: "/managed/app/data", At: at, Bytes: &size}, {Directory: "/other", At: at}}
	for _, minute := range []time.Time{at, at.Add(time.Minute)} {
		o.minute.Add(metrics.Frame{metrics.Node: {"memory.used": metrics.Value(1)}})
		o.closeMinute(minute)
	}
	for i, m := range o.history {
		frame, err := metrics.Decode(m.Content)
		if err != nil {
			t.Fatal(err)
		}
		d := frame[metrics.Directories]
		if len(d) != 1-i || i == 0 && d[metrics.DirectoryKey("/managed/app/data")].Value != 1024 {
			t.Fatal(frame)
		}
	}
}
