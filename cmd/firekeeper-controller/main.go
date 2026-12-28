// The controller commits intent, talks to the agents and serves the API.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/kodykebab/firekeeper/internal/cloudflare"
	"github.com/kodykebab/firekeeper/internal/controller"
	"github.com/kodykebab/firekeeper/internal/controller/tailnet"
	"github.com/kodykebab/firekeeper/internal/directory"
)

func main() {
	path := flag.String("config", "/etc/firekeeper/controller.yaml", "configuration file")
	version := flag.Bool("version", false, "print the version")
	flag.Parse()
	if *version {
		fmt.Println(controller.Version)
		return
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *path, log); err != nil {
		log.Error("the controller stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, path string, log *slog.Logger) error {
	configuration, err := controller.LoadConfiguration(path)
	if err != nil {
		return err
	}
	lock, err := directory.Lock(configuration.Directory)
	if err != nil {
		return err
	}
	defer lock.Close()
	running, err := controller.Open(configuration, tailnet.New(filepath.Join(configuration.Directory, controller.TailnetDirectory), log), cloudflare.URL, log)
	if err != nil {
		return err
	}
	defer running.Close()
	return running.Run(ctx)
}
