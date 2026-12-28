package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/term"
)

const (
	inspectTimeout = time.Minute
	copyTimeout    = 5 * time.Minute
	// installTimeout includes the time in which a person types the password for sudo.
	installTimeout = 15 * time.Minute
)

// inspectScript prints one fact in each line. The package manager that owns a program can replace it.
const inspectScript = `echo "machine $(uname -m)"
ip -o address show 2>/dev/null | awk '{ print "address " $4 }'
for program in firekeeper-agent firekeeper-controller; do
	file=/usr/bin/$program
	[ -e $file ] || continue
	if dpkg -S $file >/dev/null 2>&1; then echo "$program deb"
	elif rpm -qf $file >/dev/null 2>&1; then echo "$program rpm"
	elif pacman -Qqo $file >/dev/null 2>&1; then echo "$program pkg.tar.zst"
	fi
done`

// installCommands are the commands for each kind of package. The files follow.
var installCommands = map[string]string{
	"deb":         "env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --allow-downgrades",
	"rpm":         "dnf install -y -q",
	"pkg.tar.zst": "pacman -U --noconfirm",
}

var architectures = map[string]string{"x86_64": "amd64", "aarch64": "arm64"}

// temporaryDirectory is what a host may answer to mktemp, because the name goes into the next command.
var temporaryDirectory = regexp.MustCompile(`^/tmp/firekeeper\.[A-Za-z0-9]+$`)

// host runs commands through the SSH access of the user. Without a destination, it is this computer.
type host struct{ destination string }

func (h host) String() string {
	if h.destination == "" {
		return "this computer"
	}
	return "ssh " + h.destination
}

type hostFacts struct {
	architecture string
	addresses    []string
	// packages holds the kind of package that owns each program.
	packages map[string]string
}

func (h host) inspect(ctx context.Context) (hostFacts, error) {
	output, err := h.output(ctx, inspectTimeout, nil, inspectScript)
	return parseFacts(output), err
}

func parseFacts(output string) hostFacts {
	facts := hostFacts{packages: map[string]string{}}
	for line := range strings.Lines(output) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch name {
		case "machine":
			facts.architecture = architectures[value]
		case "address":
			if prefix, err := netip.ParsePrefix(value); err == nil {
				facts.addresses = append(facts.addresses, prefix.Addr().String())
			}
		default:
			facts.packages[name] = value
		}
	}
	return facts
}

// install copies the packages of one kind to the host and installs them in one step.
func (h host) install(ctx context.Context, kind string, files []string) error {
	output, err := h.output(ctx, inspectTimeout, nil, "mktemp -d /tmp/firekeeper.XXXXXXXX")
	if err != nil {
		return err
	}
	directory := strings.TrimSpace(output)
	if !temporaryDirectory.MatchString(directory) {
		return fmt.Errorf("%s gave the unexpected directory %q", h, directory)
	}
	script := "root=\n[ $(id -u) = 0 ] || root=sudo\n$root " + installCommands[kind]
	for _, path := range files {
		target := quoted(directory + "/" + filepath.Base(path))
		if err := h.copy(ctx, path, target); err != nil {
			_, cleanup := h.output(ctx, inspectTimeout, nil, "rm -rf "+directory)
			return errors.Join(err, cleanup)
		}
		script += " " + target
	}
	script += "\nstatus=$?\nrm -rf " + directory + "\nexit $status"

	ctx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()
	command := h.command(ctx, term.IsTerminal(int(os.Stdin.Fd())), script)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("the installation on %s failed: %w", h, err)
	}
	return nil
}

func (h host) copy(ctx context.Context, path, target string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = h.output(ctx, copyTimeout, file, "cat >"+target)
	return err
}

func (h host) output(ctx context.Context, timeout time.Duration, input io.Reader, script string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := h.command(ctx, false, script)
	var problem bytes.Buffer
	command.Stdin, command.Stderr = input, &problem
	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", h, err, strings.TrimSpace(problem.String()))
	}
	return string(output), nil
}

func (h host) command(ctx context.Context, terminal bool, script string) *exec.Cmd {
	if h.destination == "" {
		return exec.CommandContext(ctx, "sh", "-c", script)
	}
	arguments := []string{"-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15"}
	if terminal {
		arguments = append(arguments, "-t")
	}
	// The login shell of the user can be another one, so it only starts sh.
	return exec.CommandContext(ctx, "ssh", append(arguments, "--", h.destination, "sh -c "+quoted(script))...)
}

func quoted(text string) string { return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'" }
