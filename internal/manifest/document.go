package manifest

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/kodykebab/firekeeper/internal/model"
)

// document is the YAML form of a stack.
type document struct {
	Placement  model.Placement     `yaml:"placement,omitempty"`
	APIVersion string              `yaml:"apiVersion"`
	Kind       string              `yaml:"kind"`
	Name       string              `yaml:"name"`
	Node       string              `yaml:"node,omitempty"`
	Volumes    map[string]volume   `yaml:"volumes,omitempty"`
	Backup     *backup             `yaml:"backup,omitempty"`
	Links      map[string]link     `yaml:"links,omitempty"`
	Previews   int                 `yaml:"previews,omitempty"`
	Replace    bool                `yaml:"replace_on_unreachable,omitempty"`
	Workloads  map[string]workload `yaml:"workloads"`
}

type volume struct {
	Directory  string `yaml:"directory,omitempty"`
	Filesystem string `yaml:"filesystem,omitempty"`
	Existing   string `yaml:"existing,omitempty"`
}

type workload struct {
	Container   *container        `yaml:"container,omitempty"`
	VM          *vm               `yaml:"vm,omitempty"`
	SSH         *ssh              `yaml:"ssh,omitempty"`
	Health      *health           `yaml:"health,omitempty"`
	OnUnhealthy string            `yaml:"on_unhealthy,omitempty"`
	DependsOn   map[string]string `yaml:"depends_on,omitempty"`
	Idle        *idle             `yaml:"idle,omitempty"`
	Route       *route            `yaml:"route,omitempty"`
	Task        *task             `yaml:"task,omitempty"`
	Calls       []call            `yaml:"calls,omitempty"`
	State       string            `yaml:"state,omitempty"`
	StopTimeout duration          `yaml:"stop_timeout,omitempty"`
	Backup      *workloadBackup   `yaml:"backup,omitempty"`
}

type idle struct {
	FreezeAfter duration `yaml:"freeze_after"`
	StopAfter   duration `yaml:"stop_after,omitempty"`
}

type task struct {
	Schedule string   `yaml:"schedule,omitempty"`
	Timeout  duration `yaml:"timeout,omitempty"`
}

type call struct {
	Path     string   `yaml:"path"`
	Schedule string   `yaml:"schedule"`
	Port     uint16   `yaml:"port,omitempty"`
	Timeout  duration `yaml:"timeout,omitempty"`
}

type route struct {
	Host       string `yaml:"host"`
	Port       uint16 `yaml:"port"`
	PublicPort uint16 `yaml:"public_port,omitempty"`
	PublicHost string `yaml:"public_host,omitempty"`
}

type existing struct {
	ID      string `yaml:"id"`
	Restart string `yaml:"restart"`
}

type container struct {
	Existing  *existing        `yaml:"existing,omitempty"`
	Image     string           `yaml:"image,omitempty"`
	Build     *build           `yaml:"build,omitempty"`
	Command   []string         `yaml:"command,omitempty"`
	Arguments []string         `yaml:"args,omitempty"`
	User      string           `yaml:"user,omitempty"`
	Memory    size             `yaml:"memory,omitempty"`
	CPUs      float64          `yaml:"cpus,omitempty"`
	Init      bool             `yaml:"init,omitempty"`
	Env       map[string]value `yaml:"env,omitempty"`
	Mounts    []mount          `yaml:"mounts,omitempty"`
	Ports     []port           `yaml:"ports,omitempty"`
	LAN       *bool            `yaml:"lan,omitempty"`
}

type deployCommand struct {
	Run     []string `yaml:"run"`
	Timeout duration `yaml:"timeout,omitempty"`
}

type gitHubChecks struct {
	Workflows []string `yaml:"workflows,omitempty"`
	Statuses  []string `yaml:"statuses,omitempty"`
	Timeout   duration `yaml:"timeout,omitempty"`
}

type build struct {
	Dockerfile   string           `yaml:"dockerfile,omitempty"`
	Buildpacks   bool             `yaml:"buildpacks,omitempty"`
	Functions    bool             `yaml:"functions,omitempty"`
	Env          map[string]value `yaml:"env,omitempty"`
	BeforeDeploy *deployCommand   `yaml:"before_deploy,omitempty"`
	WaitFor      *gitHubChecks    `yaml:"wait_for,omitempty"`
	Tests        *tests           `yaml:"tests,omitempty"`
	GitHub       string           `yaml:"github,omitempty"`
	Branch       string           `yaml:"branch,omitempty"`
	PullRequest  int              `yaml:"pull_request,omitempty"`
	Directory    string           `yaml:"directory,omitempty"`
}

type tests struct {
	Image     string           `yaml:"image"`
	Run       []string         `yaml:"run"`
	Env       map[string]value `yaml:"env,omitempty"`
	Databases []string         `yaml:"databases,omitempty"`
}

type mount struct {
	Volume   string `yaml:"volume,omitempty"`
	Secret   string `yaml:"secret,omitempty"`
	Path     string `yaml:"path"`
	ReadOnly bool   `yaml:"read_only,omitempty"`
}

type port struct {
	Container uint16 `yaml:"container"`
	Host      uint16 `yaml:"host"`
	Bind      string `yaml:"bind,omitempty"`
	Protocol  string `yaml:"protocol,omitempty"`
}

type vm struct {
	Domain  string   `yaml:"domain,omitempty"`
	Image   string   `yaml:"image,omitempty"`
	SHA256  string   `yaml:"sha256,omitempty"`
	Memory  size     `yaml:"memory,omitempty"`
	CPUs    int      `yaml:"cpus,omitempty"`
	Disk    size     `yaml:"disk,omitempty"`
	Network string   `yaml:"network,omitempty"`
	Keys    []string `yaml:"keys,omitempty"`
}

type ssh struct {
	User string `yaml:"user"`
	Port uint16 `yaml:"port,omitempty"`
}

type health struct {
	TCP      uint16      `yaml:"tcp,omitempty"`
	HTTP     *healthHTTP `yaml:"http,omitempty"`
	Runtime  bool        `yaml:"runtime,omitempty"`
	Interval duration    `yaml:"interval,omitempty"`
	Timeout  duration    `yaml:"timeout,omitempty"`
	Failures int         `yaml:"failures,omitempty"`
}

type healthHTTP struct {
	Port uint16 `yaml:"port"`
	Path string `yaml:"path"`
}

// value is a text, or a mapping with the single key "secret".
type value struct {
	Text   string
	Secret string
}

func (v *value) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		v.Text = node.Value
		return nil
	}
	// The strict mode of the decoder does not reach this method, so it checks the keys itself.
	if node.Kind != yaml.MappingNode || len(node.Content) != 2 || node.Content[0].Value != "secret" || node.Content[1].Value == "" {
		return fmt.Errorf("line %d: use a text or { secret: NAME }", node.Line)
	}
	v.Secret = node.Content[1].Value
	return nil
}

func (v value) MarshalYAML() (any, error) {
	if v.Secret != "" {
		return map[string]string{"secret": v.Secret}, nil
	}
	return v.Text, nil
}

type duration time.Duration

func (d *duration) UnmarshalYAML(node *yaml.Node) error {
	parsed, err := time.ParseDuration(node.Value)
	if err != nil || parsed <= 0 {
		return fmt.Errorf("line %d: %q is not a duration such as 30s or 2m", node.Line, node.Value)
	}
	*d = duration(parsed)
	return nil
}

func (d duration) MarshalYAML() (any, error) { return model.Duration(d).String(), nil }

// size is a number of bytes. It needs a binary unit, so that nobody writes 512 and gets 512 bytes.
type size int64

var units = []struct {
	suffix string
	bytes  int64
}{{"Ti", 1 << 40}, {"Gi", 1 << 30}, {"Mi", 1 << 20}, {"Ki", 1 << 10}}

func (s *size) UnmarshalYAML(node *yaml.Node) error {
	bytes, err := ParseSize(node.Value)
	if err != nil {
		return fmt.Errorf("line %d: %w", node.Line, err)
	}
	*s = size(bytes)
	return nil
}

// ParseSize returns the bytes of a size with a unit.
func ParseSize(text string) (int64, error) {
	for _, unit := range units {
		number, found := strings.CutSuffix(text, unit.suffix)
		if !found {
			continue
		}
		count, err := strconv.ParseInt(number, 10, 64)
		if err == nil && count > 0 && count <= math.MaxInt64/unit.bytes {
			return count * unit.bytes, nil
		}
	}
	return 0, fmt.Errorf("%q is not a size such as 512Mi or 2Gi", text)
}

func (s size) MarshalYAML() (any, error) {
	for _, unit := range units {
		if int64(s)%unit.bytes == 0 {
			return fmt.Sprintf("%d%s", int64(s)/unit.bytes, unit.suffix), nil
		}
	}
	return nil, fmt.Errorf("%d bytes is not a whole number of KiB", int64(s))
}
