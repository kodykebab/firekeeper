// The agent keeps the workloads of one node in their saved state.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/agent"
	"github.com/kodykebab/firekeeper/internal/agent/volume"
	"github.com/kodykebab/firekeeper/internal/backup"
	"github.com/kodykebab/firekeeper/internal/logind"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/observe"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/runtime/container"
	"github.com/kodykebab/firekeeper/internal/runtime/libvirt"
	"github.com/kodykebab/firekeeper/internal/wake"
)

const usage = `Usage:
  firekeeper-agent [-config FILE] enroll TOKEN   join a controller, or use - to read the token from standard input
  firekeeper-agent [-config FILE] check          test runtime access and print the enrolled fingerprint
  firekeeper-agent [-config FILE] run            keep the workloads in their saved state
  firekeeper-agent [-config FILE] hold           observe only, also without the controller
  firekeeper-agent [-config FILE] unhold         end the maintenance hold
  firekeeper-agent [-config FILE] snapshot export FILE
                                                 write the newest encrypted controller snapshot to a file
  firekeeper-agent [-config FILE] set-controller ADDRESS...
                                                 follow a controller that moved
  firekeeper-agent volume create DIRECTORY       create a directory and print it for a manifest
  firekeeper-agent [-config FILE] backup-target create DIRECTORY
                                                 create a directory that keeps the backups of stacks
  firekeeper-agent version
`

func main() {
	runDialHelper()
	path := flag.String("config", "/etc/firekeeper/agent.yaml", "configuration file")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if flag.Arg(0) == backup.Command {
		if err := backup.Main(ctx); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if flag.Arg(0) == container.LinkCommand && flag.NArg() == 2 {
		if err := container.RunLink(ctx, flag.Arg(1)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := command(ctx, *path, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "firekeeper-agent:", err)
		os.Exit(1)
	}
}

func command(ctx context.Context, path string, arguments []string) error {
	if len(arguments) == 1 && arguments[0] == "version" {
		fmt.Println(agent.Version)
		return nil
	}
	if len(arguments) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if len(arguments) == 3 && arguments[0] == "volume" && arguments[1] == "create" {
		return createVolume(arguments[2])
	}
	configuration, err := agent.LoadConfiguration(path)
	if err != nil {
		return err
	}
	switch {
	case len(arguments) == 2 && arguments[0] == "enroll":
		token := arguments[1]
		if token == "-" {
			input, err := io.ReadAll(io.LimitReader(os.Stdin, 128<<10))
			if err != nil {
				return err
			}
			token = string(input)
		}
		return enroll(ctx, configuration, token)
	case len(arguments) == 1 && arguments[0] == "check":
		return checkAgent(ctx, configuration)
	case len(arguments) == 1 && (arguments[0] == "hold" || arguments[0] == "unhold"):
		return agent.SetHold(ctx, configuration.Directory, arguments[0] == "hold")
	case len(arguments) == 3 && arguments[0] == "snapshot" && arguments[1] == "export":
		return exportSnapshot(configuration, arguments[2])
	case len(arguments) == 3 && arguments[0] == "backup-target" && arguments[1] == "create":
		return createBackupTarget(configuration, arguments[2])
	case len(arguments) >= 2 && arguments[0] == "set-controller":
		return agent.SetController(configuration.Directory, arguments[1:])
	case len(arguments) == 1 && arguments[0] == "run":
		return run(ctx, configuration)
	}
	flag.Usage()
	os.Exit(2)
	return nil
}

func checkAgent(ctx context.Context, configuration agent.Configuration) error {
	runtime, err := client.New(client.WithHost(configuration.Runtime))
	if err != nil {
		return err
	}
	defer runtime.Close()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := runtime.Ping(ctx, client.PingOptions{}); err != nil {
		return fmt.Errorf("the agent cannot reach its container runtime: %w", err)
	}
	fingerprint, err := agent.EnrollmentFingerprint(configuration.Directory)
	if err != nil {
		return err
	}
	if fingerprint == "" {
		fmt.Println("unenrolled")
	} else {
		fmt.Println(fingerprint)
	}
	return nil
}

func enroll(ctx context.Context, configuration agent.Configuration, token string) error {
	hostname, err := os.Hostname()
	if err != nil {
		return err
	}
	fingerprint, approved, err := agent.Enroll(ctx, configuration.Directory, token, hostname)
	if err != nil {
		return err
	}
	fmt.Println("The node is enrolled. Its fingerprint is", fingerprint)
	if !approved {
		fmt.Println("An admin must now approve it: fk node approve NODE", fingerprint)
	}
	return nil
}

func exportSnapshot(configuration agent.Configuration, path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	at, err := agent.ExportSnapshot(configuration.Directory, file)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	fmt.Println("The snapshot is from", at.Format(time.RFC1123))
	return nil
}

func createVolume(directory string) error {
	uuid, err := volume.Create(directory)
	if err != nil {
		return err
	}
	fmt.Printf("volumes:\n  %s:\n    directory: %s\n    filesystem: %s\n", filepath.Base(directory), directory, uuid)
	return nil
}

// createBackupTarget gives a directory to the user of the agent, which writes the backups.
func createBackupTarget(configuration agent.Configuration, directory string) error {
	state, err := os.Stat(configuration.Directory)
	if err != nil {
		return err
	}
	owner := state.Sys().(*syscall.Stat_t)
	uuid, err := volume.Create(directory)
	if err != nil {
		return err
	}
	present, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	found, err := os.Stat(directory)
	if err != nil {
		return err
	}
	if len(present) > 0 && found.Sys().(*syscall.Stat_t).Uid != owner.Uid {
		return errors.New(directory + " has files of another user. Use an empty directory")
	}
	if err := errors.Join(os.Chown(directory, int(owner.Uid), int(owner.Gid)), os.Chmod(directory, 0o700)); err != nil {
		return err
	}
	fmt.Printf("The directory is ready. Add it on your computer, with names of your choice:\nfk backup target set directory NAME --node NODE --directory %s --filesystem %s\n", directory, uuid)
	return nil
}

func run(ctx context.Context, configuration agent.Configuration) error {
	var vms runtime.VMs
	var domains observe.Domains
	if configuration.Libvirt != "" {
		vms, domains = libvirt.New(configuration.Libvirt), observe.NewLibvirt(configuration.Libvirt)
	}
	registry := runtime.Registry{Address: configuration.ImageAddress, Password: rand.Text()}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	var observed []*observe.Runtime
	for _, socket := range configuration.Sockets() {
		runtime, err := observe.NewRuntime(socket, socket == configuration.Runtime)
		if err != nil {
			return fmt.Errorf("observe %s: %w", socket, err)
		}
		defer runtime.Close()
		observed = append(observed, runtime)
	}
	connectBus := func() (*dbus.Conn, error) { return dbus.ConnectSystemBus() }
	return agent.Run(ctx, agent.Options{
		Directory: configuration.Directory, Host: agent.ThisHost(), Log: log, Observed: observed, Domains: domains,
		WatchHost: func(ctx context.Context, handler logind.Handler) {
			logind.Watch(ctx, connectBus, handler, log)
		},
		Suspender: logind.NewSuspender(connectBus), NetworkCard: configuration.NetworkCard, SendWake: wake.Send,
		CheckVolume: volume.Problem, Filesystem: volume.Filesystem, VolumeDirectory: configuration.Volumes, StorageClass: configuration.StorageClass, Locations: configuration.Locations, VMs: vms, Listen: configuration.ListenAddresses,
		ImageDirectory: configuration.Images, Registry: registry, Router: configuration.Router,
		PublicListeners: agent.PublicListeners, PublicAddresses: configuration.PublicAddresses,
		PublicSocket: model.PublicSocket,
		NewContainers: func(authority string) (runtime.Containers, error) {
			return container.New(container.Options{
				Socket: configuration.Runtime, Authority: authority,
				SecretDirectory: configuration.Directory + "/secret-files", LANAddress: configuration.Address, Registry: registry,
			})
		},
	})
}
