package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	controllerConfig = "/etc/firekeeper/controller.yaml"
	agentConfig      = "/etc/firekeeper/agent.yaml"
)

type setupHost struct {
	controller, agent bool
	runtime           string
}

func installed(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

// localCommand never passes an invitation as an argument.
func localCommand(ctx context.Context, limit time.Duration, input io.Reader, output io.Writer, program string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	command := exec.CommandContext(ctx, program, args...)
	command.Stdin, command.Stdout, command.Stderr = input, output, os.Stderr
	command.WaitDelay = 2 * time.Second
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s %s: %w", program, strings.Join(args, " "), err)
	}
	return nil
}

func privileged(ctx context.Context, args ...string) error {
	return localCommand(ctx, installTimeout, os.Stdin, os.Stdout, "sudo", args...)
}

func localSetup(ctx context.Context) (setupHost, error) {
	var host setupHost
	for _, program := range []string{controllerProgram, agentProgram} {
		isController := program == controllerProgram
		path := "/usr/bin/" + program
		flag, config := "version", agentConfig
		if isController {
			flag, config = "-version", controllerConfig
		}
		if !installed(path) {
			if installed(config) || installed("/var/lib/"+program) {
				return host, fmt.Errorf("found existing %s state without its program. Check the recovery guide", program)
			}
			continue
		}
		var out strings.Builder
		if err := localCommand(ctx, callTimeout, nil, &out, path, flag); err != nil {
			return host, err
		}
		if strings.TrimSpace(out.String()) != version {
			return host, fmt.Errorf("%s and fk have different versions. Check the upgrade guide before continuing", program)
		}
		if isController {
			host.controller = true
		} else {
			host.agent = true
		}
	}
	return host, nil
}

func (h *setupHost) plan(ctx context.Context) error {
	if !h.agent && !h.controller {
		choice, err := chooseSetup(ctx, "Install on this host", "Controller and agent (recommended)", "Controller only", "Agent only", "Command line only")
		if err != nil {
			return err
		}
		h.controller = choice == 0 || choice == 1
		h.agent = choice == 0 || choice == 2
	}
	if !h.agent && !h.controller {
		return nil
	}
	if !installed("/run/systemd/system") {
		return usageError("the controller and agent require a running systemd")
	}
	if h.agent && !installed(agentConfig) {
		if installed("/run/docker.sock") {
			fmt.Println("Detected Docker on this host.")
		}
		choice, err := chooseSetup(ctx, "Container runtime", "Rootless Podman (recommended)", "Docker (grants root-equivalent access)")
		if err != nil {
			return err
		}
		h.runtime = []string{"podman", "docker"}[choice]
	}
	return nil
}

func (h setupHost) install(ctx context.Context) error {
	var programs, dependencies []string
	if h.controller && !installed("/usr/bin/"+controllerProgram) {
		programs = append(programs, controllerProgram)
	}
	if h.agent && !installed("/usr/bin/"+agentProgram) {
		programs = append(programs, agentProgram)
	}
	switch h.runtime {
	case "podman":
		for _, pkg := range []string{"podman", "uidmap", "netavark", "iptables", "dbus-user-session"} {
			if !debInstalled(ctx, pkg) {
				dependencies = append(dependencies, pkg)
			}
		}
	case "docker":
		if !installed("/run/docker.sock") {
			if installed("/usr/bin/docker") {
				return errors.New("start Docker on /run/docker.sock before setup")
			}
			dependencies = append(dependencies, "docker.io")
		}
		if !installed("/usr/sbin/nft") {
			dependencies = append(dependencies, "nftables")
		}
	}
	if len(programs)+len(dependencies) == 0 {
		return nil
	}
	if err := checkDistribution(); err != nil {
		return err
	}
	fmt.Println("Packages:", strings.Join(append(slices.Clone(programs), dependencies...), ", "))
	if err := confirm(ctx, "Install these packages?", false); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "firekeeper-packages-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if len(programs) > 0 {
		release, err := openRelease(ctx, releasesURL, version, dir, releaseKey)
		if err != nil {
			return err
		}
		for _, program := range programs {
			name := fmt.Sprintf("%s_%s_linux_%s.deb", program, version, runtime.GOARCH)
			path, err := release.fetch(ctx, name)
			if err != nil {
				return err
			}
			dependencies = append(dependencies, path)
		}
	}
	if err := privileged(ctx, "apt-get", "update"); err != nil {
		return err
	}
	return privileged(ctx, append([]string{"apt-get", "install", "--no-remove", "--no-upgrade", "-y"}, dependencies...)...)
}

func debInstalled(ctx context.Context, name string) bool {
	var out strings.Builder
	return localCommand(ctx, callTimeout, nil, &out, "dpkg-query", "-W", "-f=${Status}", name) == nil && strings.TrimSpace(out.String()) == "install ok installed"
}

func checkDistribution() error {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return err
	}
	fields := map[string]string{}
	for line := range strings.Lines(string(data)) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			fields[k] = strings.Trim(v, "\"")
		}
	}
	switch fields["ID"] + ":" + fields["VERSION_ID"] {
	case "debian:12", "debian:13", "ubuntu:24.04":
		if runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64" {
			return nil
		}
	}
	return usageError("guided installation needs Debian 12 or 13 or Ubuntu 24.04 on amd64 or arm64")
}
