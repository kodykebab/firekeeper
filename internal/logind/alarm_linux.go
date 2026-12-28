package logind

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// alarm wakes the host through its clock. The kernel programs the clock when the host goes to sleep.
type alarm struct {
	mutex sync.Mutex
	// timer is a file descriptor, or zero before the first use.
	timer int
}

// set replaces the time. Zero turns the alarm off.
func (a *alarm) set(at time.Time) error {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	if a.timer == 0 {
		if at.IsZero() {
			return nil
		}
		timer, err := unix.TimerfdCreate(unix.CLOCK_BOOTTIME_ALARM, unix.TFD_CLOEXEC|unix.TFD_NONBLOCK)
		if errors.Is(err, unix.EPERM) {
			return errNotAllowed
		}
		if err != nil {
			return fmt.Errorf("the clock of this host cannot wake it: %w", err)
		}
		a.timer = timer
	}
	var setting unix.ItimerSpec
	if !at.IsZero() {
		setting.Value = unix.NsecToTimespec(max(int64(time.Until(at)), 1))
	}
	return unix.TimerfdSettime(a.timer, 0, &setting, nil)
}
