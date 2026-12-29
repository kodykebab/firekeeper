package model

import (
	"testing"
	"time"
)

func TestDurationText(t *testing.T) {
	for duration, want := range map[time.Duration]string{
		0: "0s", 10 * time.Second: "10s", time.Minute: "1m", 90 * time.Second: "1m30s", 10 * time.Minute: "10m",
		time.Hour: "1h", 90 * time.Minute: "1h30m", time.Hour + 30*time.Second: "1h0m30s", 20 * time.Hour: "20h", 1500 * time.Millisecond: "1.5s",
	} {
		got := Duration(duration).String()
		if again, err := time.ParseDuration(got); got != want || err != nil || again != duration {
			t.Errorf("%s: got %s, want %s", duration, got, want)
		}
	}
}
