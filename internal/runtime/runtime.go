// Package runtime defines what the agent needs from a container runtime and from libvirt.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"

	"github.com/kodykebab/firekeeper/internal/model"
)

// ErrRefused marks an error after which the call certainly had no effect. After any other
// error, the call may still have run.
var ErrRefused = errors.New("the runtime refused the call")

// ErrImageUnavailable means that a later download of the image can work without a change by a person.
var ErrImageUnavailable = errors.New("the image is not available now")

// ErrImageMissing means that the host no longer has the image. It implies ErrRefused.
var ErrImageMissing = fmt.Errorf("%w: the image is missing", ErrRefused)

// Containers controls the containers that carry the labels of one authority.
type Containers interface {
	// List returns every container of the authority, and the ones of other tools with these IDs. It leaves out missing
	// ones. An error means that nothing is known.
	List(ctx context.Context, existing []string) ([]model.Instance, error)
	// Pull fetches an image and returns its digest reference.
	Pull(ctx context.Context, image string) (string, error)
	// Create makes a container under its unique name.
	Create(ctx context.Context, request CreateRequest) (string, error)
	Start(ctx context.Context, id string) error
	// Stop sends one stop signal. It never forces the container to stop.
	Stop(ctx context.Context, id string) error
	Kill(ctx context.Context, id string) error
	// Freeze stops all processes of a running container without ending them. Its memory stays.
	Freeze(ctx context.Context, id string) error
	Thaw(ctx context.Context, id string) error
	// SetRestartPolicy changes an existing container without a restart.
	SetRestartPolicy(ctx context.Context, id, policy string) error
	// Delete removes a container that does not run. It fails for a running one.
	Delete(ctx context.Context, id string) error
	// Dial connects to a TCP port inside the container.
	Dial(ctx context.Context, id string, port uint16) (net.Conn, error)
	// Logs writes the last lines of the output. With follow it continues until the container or the context ends.
	Logs(ctx context.Context, id string, follow bool, tail int, stdout, stderr io.Writer) error
	// Exec runs a command in a running container until it ends. The end of the context also ends the command.
	Exec(ctx context.Context, id string, request ExecRequest) (exitCode int, err error)
	// Test runs commands next to the source of an app, until one fails. It must not run during a build.
	Test(ctx context.Context, request TestRequest) error
	// StartTestDatabase creates and starts a container with empty volumes that only the tests reach. Test removes it.
	StartTestDatabase(ctx context.Context, request CreateRequest) (id string, err error)
	// Build makes an image from a tar archive, saves it in the registry and returns its digest.
	Build(ctx context.Context, request BuildRequest) (digest string, err error)
	// RemoveHelpers ends and deletes the helpers of an agent that died.
	RemoveHelpers(ctx context.Context) error
	// CleanBuilds ends and deletes what a build left. It must not run during a build.
	CleanBuilds(ctx context.Context) error
	// CleanSecrets deletes the secret files of containers that are gone. It must not run during a call of Create.
	CleanSecrets(ctx context.Context) error
	// HasVolume reports whether the runtime has a volume with this name. The start of a container would create it empty.
	HasVolume(ctx context.Context, name string) (bool, error)
	// Settings reads how another tool configured a container, with the values of its environment. It changes nothing.
	Settings(ctx context.Context, id string) (model.ContainerSettings, error)
	// RunHelper runs a command of the agent in a container of its own until it ends. The end of the context also ends it.
	RunHelper(ctx context.Context, request HelperRequest) error
	// KeepLinks makes the helper containers match the links, and connects the running containers of their stacks to them.
	KeepLinks(ctx context.Context, links []Link) error
	// StartCopy starts a second container of a workload, without its ports. All copies of a stack share a network that
	// leads nowhere. List leaves them out.
	StartCopy(ctx context.Context, request CreateRequest) (id string, err error)
	// Copy returns the state of a copy.
	Copy(ctx context.Context, id string) (model.Instance, error)
	// RemoveCopies ends and deletes every copy.
	RemoveCopies(ctx context.Context) error
	// Watch calls changed after each runtime event, until the stream breaks.
	Watch(ctx context.Context, changed func()) error
}

// LinkSocket is the name of the socket of the agent in the directory of a link.
const LinkSocket = "agent.sock"

// Link is a name in the network of a stack. Each connection to it goes to the socket in the directory.
type Link struct {
	Stack     string
	Name      string
	Port      uint16
	Directory string
}

// The two helpers can run at the same time.
const (
	HelperWorker = "helper"
	HelperReader = "reader"
)

// HelperRequest is a command of the agent that needs the rights of the runtime on some directories.
type HelperRequest struct {
	// Name is HelperWorker or HelperReader. A new helper ends an older one with the same name.
	Name        string
	Command     string
	Directories []HelperDirectory
	MemoryBytes int64
}

// HelperDirectory is a directory of the host, or a volume of the runtime, and its path in the helper.
type HelperDirectory struct {
	Source string
	// Volume replaces Source.
	Volume   string
	Path     string
	ReadOnly bool
}

// Registry is the loopback address where the runtime finds the images that Firekeeper built.
type Registry struct {
	Address  string
	Password string
}

// BuildRequest is one build of an app.
type BuildRequest struct {
	WorkloadID string
	// ID is unique for each build.
	ID         string
	Archive    io.Reader
	Dockerfile string
	// Buildpacks replaces the Dockerfile.
	Buildpacks bool
	// Environment has the settings for the buildpacks.
	Environment map[string]string
	MemoryBytes int64
	Log         io.Writer
}

// TestRequest is the commands that must succeed before a build.
type TestRequest struct {
	// Prepare starts the databases of the tests. Nil means that they need none.
	Prepare     func(ctx context.Context) error
	Image       string
	Commands    []string
	Environment map[string]string
	Archive     io.Reader
	MemoryBytes int64
	Log         io.Writer
}

// ExecRequest is one command for a running container.
type ExecRequest struct {
	Command []string
	// Terminal gives the command a terminal. It then has only one output.
	Terminal    bool
	Input       io.Reader
	Output      io.Writer
	ErrorOutput io.Writer
	Sizes       <-chan TerminalSize
}

// TerminalSize is the size of a terminal in characters.
type TerminalSize struct {
	Rows    uint16 `json:"rows"`
	Columns uint16 `json:"columns"`
}

// BaseRequest is an image that several disks share.
type BaseRequest struct {
	Name string
	// Image is a URL. SHA256 can be empty.
	Image, SHA256 string
}

// DiskRequest is a new disk that starts with the content of a base and holds only its own changes.
type DiskRequest struct {
	Name  string
	Base  string
	Bytes int64
}

// VMRequest is everything that a new VM needs. Its disk exists.
type VMRequest struct {
	Intent model.Intent
	Disk   string
	// Base is empty for a disk that holds everything itself.
	Base string
}

// VMs controls libvirt domains.
type VMs interface {
	HasDisk(ctx context.Context, name string) (bool, error)
	// CreateBase downloads an image and returns its checksum. After an error, a part of it can remain.
	CreateBase(ctx context.Context, request BaseRequest) (sha256 string, err error)
	// UsedBases returns the names of the disks that another disk needs.
	UsedBases(ctx context.Context) ([]string, error)
	CreateDisk(ctx context.Context, request DiskRequest) error
	// DeleteDisk deletes a disk or a base.
	DeleteDisk(ctx context.Context, name string) error
	// Define creates a domain or changes one that is shut off. It can be repeated.
	Define(ctx context.Context, request VMRequest) error
	// Undefine deletes a domain that Define made. Its disk stays.
	Undefine(ctx context.Context, uuid string) error
	// List returns the state of the domains with these UUIDs. It leaves out missing domains.
	List(ctx context.Context, uuids []string) ([]model.Instance, error)
	// Problem returns why Firekeeper must not change the domain, or "".
	Problem(ctx context.Context, uuid string, volumes []model.Volume) (string, error)
	Start(ctx context.Context, uuid string) error
	// Stop requests one guest shutdown.
	Stop(ctx context.Context, uuid string) error
	Kill(ctx context.Context, uuid string) error
	// Dial connects to a TCP port of a running domain, and never to another host.
	Dial(ctx context.Context, uuid string, port uint16) (net.Conn, error)
	// Watch calls changed after each domain event, until the stream breaks.
	Watch(ctx context.Context, changed func()) error
}

// CreateRequest is everything that a container needs.
type CreateRequest struct {
	Authority   string
	Intent      model.Intent
	Image       string // a digest reference
	Environment map[string]string
	// Secrets holds the versions of all secrets in this request.
	Secrets map[string]uint64
	// SecretFiles maps a path in the container to the content of the file.
	SecretFiles map[string][]byte
}

// ContainerName returns the name that is unique for each generation of a workload.
func ContainerName(intent model.Intent) string {
	return "fk-" + intent.Stack + "." + intent.Name + "-" + strconv.FormatUint(intent.InstanceGeneration(), 10)
}
