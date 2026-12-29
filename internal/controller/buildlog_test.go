package controller

import (
	"context"
	"strings"
	"testing"
)

func TestBuildLogKeepsItsEnd(t *testing.T) {
	open := &build{ended: make(chan struct{}), log: buildLog{more: make(chan struct{})}}
	open.log.add([]byte("first\n"))
	started, received := make(chan struct{}), make(chan string, 1)
	go func() {
		var text strings.Builder
		open.followLog(context.Background(), func(part []byte) error {
			if text.Len() == 0 {
				close(started)
			}
			text.Write(part)
			return nil
		})
		received <- text.String()
	}()
	<-started
	if part, _, _ := open.log.after(0); string(part) != "first\n" || string(open.log.end()) != "first\n" {
		t.Errorf("a short log is %q", part)
	}
	line := strings.Repeat("x", 1023) + "\n"
	for range 3 * keptLog / len(line) {
		open.log.add([]byte(line))
	}
	open.log.add([]byte("last\n"))
	close(open.ended)
	if text := <-received; !strings.HasPrefix(text, "first\n") || !strings.HasSuffix(text, "last\n") {
		t.Error("a reader misses the start or the end")
	}
	late, _, _ := open.log.after(0)
	for name, text := range map[string]string{"a late reader": string(late), "the saved log": string(open.log.end())} {
		if !strings.HasPrefix(text, cutLog) || !strings.HasSuffix(text, "last\n") || len(text) > 2*keptLog+len(cutLog) {
			t.Errorf("%s gets %d bytes from %.40q", name, len(text), text)
		}
	}
}
