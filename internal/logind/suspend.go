package logind

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// errNotAllowed names the command that gives the rights.
var errNotAllowed = errors.New("the agent may not suspend this host. Run on the host: sudo firekeeper-agent-setup sleep")

// Suspender suspends this host and knows who would be disturbed.
type Suspender struct {
	connect func() (*dbus.Conn, error)
	alarm   alarm
}

// NewSuspender returns a Suspender that opens a connection to the bus for each call.
func NewSuspender(connect func() (*dbus.Conn, error)) *Suspender { return &Suspender{connect: connect} }

type session struct {
	ID     string
	UserID uint32
	User   string
	Seat   string
	Path   dbus.ObjectPath
}

type inhibitor struct {
	What, Who, Why, Mode string
	UserID, ProcessID    uint32
}

// Obstacles names the people who are logged in, and the programs that forbid sleep.
func (s *Suspender) Obstacles(ctx context.Context) ([]string, error) {
	connection, err := s.connect()
	if err != nil {
		return nil, err
	}
	defer connection.Close()
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var sessions []session
	if err := connection.Object(service, path).CallWithContext(ctx, manager+".ListSessions", 0).Store(&sessions); err != nil {
		return nil, fmt.Errorf("list the sessions: %w", err)
	}
	var obstacles []string
	for _, session := range sessions {
		var class dbus.Variant
		err := connection.Object(service, session.Path).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, service+".Session", "Class").Store(&class)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// A session that ended meanwhile has no class. The others are services, jobs and login screens.
		name, _ := class.Value().(string)
		if text := session.User + " is logged in"; err == nil && strings.HasPrefix(name, "user") && !slices.Contains(obstacles, text) {
			obstacles = append(obstacles, text)
		}
	}
	var inhibitors []inhibitor
	if err := connection.Object(service, path).CallWithContext(ctx, manager+".ListInhibitors", 0).Store(&inhibitors); err != nil {
		return nil, fmt.Errorf("list the programs that forbid sleep: %w", err)
	}
	for _, inhibitor := range inhibitors {
		what := strings.Split(inhibitor.What, ":")
		if strings.HasPrefix(inhibitor.Mode, "block") && (slices.Contains(what, "sleep") || slices.Contains(what, "idle")) {
			obstacles = append(obstacles, fmt.Sprintf("the program %s forbids it: %s", inhibitor.Who, inhibitor.Why))
		}
	}
	return obstacles, nil
}

// Suspend suspends the host. The clock of the host wakes it at the given time, unless that is zero.
func (s *Suspender) Suspend(ctx context.Context, wakeAt time.Time) error {
	if err := s.alarm.set(wakeAt); err != nil {
		return err
	}
	err := s.suspend(ctx)
	if err != nil {
		s.Resumed()
	}
	return err
}

func (s *Suspender) suspend(ctx context.Context) error {
	connection, err := s.connect()
	if err != nil {
		return err
	}
	defer connection.Close()
	err = connection.Object(service, path).CallWithContext(ctx, manager+".Suspend", 0, false).Err
	var refused dbus.Error
	if errors.As(err, &refused) && (refused.Name == "org.freedesktop.DBus.Error.AccessDenied" || refused.Name == "org.freedesktop.DBus.Error.InteractiveAuthorizationRequired") {
		return errNotAllowed
	}
	if err != nil {
		return fmt.Errorf("the host refused to sleep: %w", err)
	}
	return nil
}

// Resumed forgets the time at which the clock wakes the host.
func (s *Suspender) Resumed() { s.alarm.set(time.Time{}) }
