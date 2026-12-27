// Package libvirt controls existing libvirt domains.
package libvirt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/digitalocean/go-libvirt"
	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// processDirectory holds one file per running domain. QEMU writes it when the domain starts.
const processDirectory = "/run/libvirt/qemu"

// Driver controls the domains of one libvirt daemon. It opens a new connection for each
// operation, so a restart of the daemon needs no recovery.
type Driver struct {
	socket string
}

var _ runtime.VMs = (*Driver)(nil)

// New returns a driver for a socket path such as /run/libvirt/libvirt-sock.
func New(socket string) *Driver { return &Driver{socket: socket} }

// List implements runtime.VMs.
func (d *Driver) List(ctx context.Context, uuids []string) ([]model.Instance, error) {
	client, disconnect, err := d.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer disconnect()
	var instances []model.Instance
	for _, id := range uuids {
		domain, err := lookup(client, id)
		if libvirt.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		instance, err := observe(client, domain, id)
		if err != nil {
			return nil, fmt.Errorf("domain %s: %w", domain.Name, err)
		}
		instances = append(instances, instance)
	}
	return instances, nil
}

// Start implements runtime.VMs.
func (d *Driver) Start(ctx context.Context, id string) error {
	return d.change(ctx, id, func(client *libvirt.Libvirt, domain libvirt.Domain) error {
		err := client.DomainCreate(domain)
		// libvirt removes the process of a failed start before it answers.
		if errors.As(err, new(libvirt.Error)) {
			return fmt.Errorf("%w: %w", runtime.ErrRefused, err)
		}
		return err
	})
}

// Stop implements runtime.VMs.
func (d *Driver) Stop(ctx context.Context, id string) error {
	return d.change(ctx, id, (*libvirt.Libvirt).DomainShutdown)
}

// Kill implements runtime.VMs.
func (d *Driver) Kill(ctx context.Context, id string) error {
	return d.change(ctx, id, (*libvirt.Libvirt).DomainDestroy)
}

func (d *Driver) change(ctx context.Context, id string, call func(*libvirt.Libvirt, libvirt.Domain) error) error {
	client, disconnect, err := d.connect(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", runtime.ErrRefused, err)
	}
	defer disconnect()
	domain, err := lookup(client, id)
	if err != nil {
		return fmt.Errorf("%w: %w", runtime.ErrRefused, err)
	}
	return refused(call(client, domain))
}

// Watch implements runtime.VMs.
func (d *Driver) Watch(ctx context.Context, changed func()) error {
	client, disconnect, err := d.connect(ctx)
	if err != nil {
		return err
	}
	defer disconnect()
	events, err := client.LifecycleEvents(ctx)
	if err != nil {
		return err
	}
	// The library blocks when nobody reads, so this loop ends only when the channel closes.
	for range events {
		changed()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return io.EOF
}

type connection struct{ net.Conn }

// Dial lets the library use an open connection.
func (c connection) Dial() (net.Conn, error) { return c.Conn, nil }

// connect ties the connection to the context, because the library has no timeouts. A read
// deadline does not work, because the library repeats a read that times out.
func (d *Driver) connect(ctx context.Context) (client *libvirt.Libvirt, disconnect func(), err error) {
	socket, err := new(net.Dialer).DialContext(ctx, "unix", d.socket)
	if err != nil {
		return nil, nil, err
	}
	release := context.AfterFunc(ctx, func() { socket.Close() })
	client = libvirt.NewWithDialer(connection{socket})
	if err := client.ConnectToURI(libvirt.QEMUSystem); err != nil {
		release()
		socket.Close()
		return nil, nil, err
	}
	return client, func() {
		release()
		socket.Close()
		<-client.Disconnected()
	}, nil
}

func lookup(client *libvirt.Libvirt, id string) (libvirt.Domain, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return libvirt.Domain{}, err
	}
	return client.DomainLookupByUUID(libvirt.UUID(parsed))
}

func observe(client *libvirt.Libvirt, domain libvirt.Domain, id string) (model.Instance, error) {
	code, reason, err := client.DomainGetState(domain, 0)
	if err != nil {
		return model.Instance{}, err
	}
	state := libvirt.DomainState(code)
	kibibytes, err := client.DomainGetMaxMemory(domain)
	if err != nil {
		return model.Instance{}, err
	}
	instance := model.Instance{RuntimeID: id, State: observed(state, reason), RawState: stateNames[state], MemoryBytes: int64(kibibytes) << 10}
	switch instance.State {
	case model.ObservedPaused:
		instance.Reason = "libvirt reports " + instance.RawState
		if name := pauseReasons[libvirt.DomainPausedReason(reason)]; state == libvirt.DomainPaused && name != "" {
			instance.Reason += ": " + name
		}
	case model.ObservedRunning:
		instance.StartedAt, err = startedAt(domain.Name)
	}
	return instance, err
}

// startedAt returns the start of the current run. libvirt itself does not report it.
func startedAt(name string) (time.Time, error) {
	information, err := os.Stat(filepath.Join(processDirectory, name+".pid"))
	if err != nil {
		return time.Time{}, fmt.Errorf("the start time is not known: %w", err)
	}
	return information.ModTime(), nil
}

func observed(state libvirt.DomainState, reason int32) model.ObservedState {
	switch state {
	case libvirt.DomainRunning:
		return model.ObservedRunning
	case libvirt.DomainShutoff:
		return model.ObservedStopped
	case libvirt.DomainShutdown:
		return model.ObservedStopping
	case libvirt.DomainCrashed:
		return model.ObservedCrashed
	case libvirt.DomainPaused:
		if libvirt.DomainPausedReason(reason) == libvirt.DomainPausedShuttingDown {
			return model.ObservedStopping
		}
		return model.ObservedPaused
	case libvirt.DomainBlocked, libvirt.DomainPmsuspended:
		return model.ObservedPaused
	}
	return model.ObservedOther
}

var stateNames = map[libvirt.DomainState]string{
	libvirt.DomainNostate: "no state", libvirt.DomainRunning: "running", libvirt.DomainBlocked: "blocked",
	libvirt.DomainPaused: "paused", libvirt.DomainShutdown: "shutting down", libvirt.DomainShutoff: "shut off",
	libvirt.DomainCrashed: "crashed", libvirt.DomainPmsuspended: "suspended by the guest",
}

var pauseReasons = map[libvirt.DomainPausedReason]string{
	libvirt.DomainPausedUser: "a user paused it", libvirt.DomainPausedMigration: "a migration runs",
	libvirt.DomainPausedSave: "a save runs", libvirt.DomainPausedDump: "a memory dump runs",
	libvirt.DomainPausedIoerror: "a disk error", libvirt.DomainPausedWatchdog: "the watchdog fired",
	libvirt.DomainPausedSnapshot: "a snapshot runs", libvirt.DomainPausedCrashed: "the guest crashed",
	libvirt.DomainPausedStartingUp: "it starts",
}

// refused marks the errors of a call that libvirt rejected before it did anything.
func refused(err error) error {
	var answer libvirt.Error
	if !errors.As(err, &answer) {
		return err
	}
	switch libvirt.ErrorNumber(answer.Code) {
	case libvirt.ErrNoDomain, libvirt.ErrOperationInvalid, libvirt.ErrOperationDenied, libvirt.ErrAccessDenied, libvirt.ErrConfigUnsupported:
		return fmt.Errorf("%w: %w", runtime.ErrRefused, err)
	}
	return err
}
