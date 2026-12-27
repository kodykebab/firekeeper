// Package logind learns from systemd-logind when the host sleeps or shuts down.
package logind

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	service = "org.freedesktop.login1"
	path    = dbus.ObjectPath("/org/freedesktop/login1")
	manager = "org.freedesktop.login1.Manager"

	callTimeout   = 5 * time.Second
	retryInterval = time.Minute
	// These are the longest times for which the agent delays the host. logind itself waits for 5 seconds.
	sleepTimeout    = time.Second
	shutdownTimeout = 4 * time.Second
)

// Handler gets the changes of the host.
type Handler interface {
	// Sleep runs before the host sleeps. The context ends when the host must not wait longer.
	Sleep(ctx context.Context)
	// Wake runs after the host resumed, and also when a sleep failed.
	Wake()
	// Shutdown runs before the host shuts down or restarts. The context ends as for Sleep.
	Shutdown(ctx context.Context)
}

// Watch calls the handler until the context ends. Without logind it only logs that fact.
func Watch(ctx context.Context, connect func() (*dbus.Conn, error), handler Handler, log *slog.Logger) {
	reported := false
	for ctx.Err() == nil {
		err := watch(ctx, connect, handler)
		if ctx.Err() != nil {
			return
		}
		if !reported {
			log.Warn("logind does not answer, so the agent cannot announce sleep", "error", err)
			reported = true
		}
		select {
		case <-ctx.Done():
		case <-time.After(retryInterval):
		}
	}
}

func watch(ctx context.Context, connect func() (*dbus.Conn, error), handler Handler) error {
	connection, err := connect()
	if err != nil {
		return err
	}
	defer connection.Close()
	signals := make(chan *dbus.Signal, 16)
	connection.Signal(signals)
	for _, member := range []string{"PrepareForSleep", "PrepareForShutdown"} {
		if err := connection.AddMatchSignalContext(ctx, dbus.WithMatchSender(service), dbus.WithMatchObjectPath(path), dbus.WithMatchInterface(manager), dbus.WithMatchMember(member)); err != nil {
			return err
		}
	}
	held, err := inhibit(ctx, connection)
	if err != nil {
		return err
	}
	defer func() { held.release() }()
	asleep := false
	// Without the bus, nobody reports the end of the sleep.
	defer func() {
		if asleep && ctx.Err() == nil {
			handler.Wake()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case signal, open := <-signals:
			if !open {
				return errors.New("the connection to the bus ended")
			}
			var starts bool
			if err := dbus.Store(signal.Body, &starts); err != nil {
				continue
			}
			switch {
			case signal.Name == manager+".PrepareForShutdown" && starts:
				shutdown, cancel := context.WithTimeout(ctx, shutdownTimeout)
				handler.Shutdown(shutdown)
				cancel()
				held.release()
			case signal.Name == manager+".PrepareForSleep" && starts:
				asleep = true
				sleep, cancel := context.WithTimeout(ctx, sleepTimeout)
				handler.Sleep(sleep)
				cancel()
				held.release()
			default:
				asleep = false
				handler.Wake()
				held.release()
				if held, err = inhibit(ctx, connection); err != nil {
					return err
				}
			}
		}
	}
}

// locks delay a sleep and a shutdown while they are open.
type locks []*os.File

// release lets the host continue. A second call does nothing.
func (l locks) release() {
	for _, lock := range l {
		lock.Close()
	}
}

// inhibit takes one lock for each event. An unprivileged user cannot take both with one call.
func inhibit(ctx context.Context, connection *dbus.Conn) (locks, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var held locks
	for _, event := range []string{"sleep", "shutdown"} {
		var descriptor dbus.UnixFD
		err := connection.Object(service, path).CallWithContext(ctx, manager+".Inhibit", 0,
			event, "Firekeeper agent", "Announce the event and stop new changes", "delay").Store(&descriptor)
		if err != nil {
			held.release()
			return nil, fmt.Errorf("delay the %s: %w", event, err)
		}
		held = append(held, os.NewFile(uintptr(descriptor), "logind inhibitor"))
	}
	return held, nil
}
