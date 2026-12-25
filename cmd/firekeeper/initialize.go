package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/kodykebab/firekeeper/internal/controller"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/transport"
)

func initCommand() *cobra.Command {
	var configuration controller.Configuration
	var path string
	command := &cobra.Command{
		Use: "init", Short: "Create a new controller on this host", Args: arguments(0, 0),
		RunE: func(*cobra.Command, []string) error { return initialize(configuration, path) },
	}
	command.Flags().StringVar(&path, "config", "/etc/firekeeper/controller.yaml", "configuration file to write")
	command.Flags().StringVar(&configuration.Directory, "directory", "/var/lib/firekeeper-controller", "state directory")
	command.Flags().StringSliceVar(&configuration.Listen, "listen", nil, "addresses with ports (default: the LAN address and localhost, port 7443)")
	return command
}

func initialize(configuration controller.Configuration, path string) error {
	if len(configuration.Listen) == 0 {
		address, err := transport.LANAddress()
		if err != nil {
			return err
		}
		configuration.Listen = []string{address + ":7443", "127.0.0.1:7443"}
		configuration.Addresses = configuration.Listen[:1]
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return usageError("%s already exists", path)
	}
	home, key, err := deviceKey()
	if err != nil {
		return err
	}
	name, err := os.Hostname()
	if err != nil {
		return err
	}
	public, err := controller.Initialize(configuration.Directory, name, key.Public())
	if err != nil {
		return err
	}
	if err := configuration.Save(path); err != nil {
		return err
	}
	saved := remote.Controller{Addresses: configuration.Listen, PublicKey: public}
	if err := saved.Save(filepath.Join(home, controllerFile)); err != nil {
		return err
	}
	fmt.Println("The controller is ready. Its fingerprint is", public.Fingerprint())
	fmt.Println("Start it with: firekeeper-controller -config", path)
	return nil
}
