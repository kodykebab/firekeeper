package controller

import (
	"bytes"
	"context"
	"sync"
)

const (
	// keptLog is how much of the log of a build stays.
	keptLog = 256 << 10
	cutLog  = "[The start of this log is not saved.]\n"
)

// buildLog holds the end of the log of a running build. A slow reader never slows the build.
type buildLog struct {
	mutex sync.Mutex
	data  []byte
	lost  int           // the length of the start that is gone
	more  chan struct{} // closes with the next part
}

func (l *buildLog) add(part []byte) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.data = append(l.data, part...)
	if len(l.data) > 2*keptLog {
		cut := len(l.data) - keptLog
		l.data, l.lost = bytes.Clone(l.data[cut:]), l.lost+cut // a reader can still have the old array
	}
	close(l.more)
	l.more = make(chan struct{})
}

// after returns what follows the position, the next position, and a channel that closes when there is more.
func (l *buildLog) after(position int) (part []byte, next int, more <-chan struct{}) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	next = l.lost + len(l.data)
	if position < l.lost {
		return append([]byte(cutLog), l.data...), next, l.more
	}
	return l.data[position-l.lost:], next, l.more
}

// end returns the part that stays after the build.
func (l *buildLog) end() []byte {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.lost+len(l.data) <= keptLog {
		return l.data
	}
	return append([]byte(cutLog), l.data[len(l.data)-keptLog:]...)
}

// followLog sends the log from its start until the build ends.
func (b *build) followLog(ctx context.Context, send func([]byte) error) error {
	for position, over := 0, false; ; {
		part, next, more := b.log.after(position)
		if len(part) > 0 {
			if err := send(part); err != nil {
				return err
			}
			position = next
			continue
		}
		if over {
			return nil
		}
		select {
		case <-more:
		case <-b.ended:
			over = true // the last part can be new
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
