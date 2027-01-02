package controller

import (
	"bytes"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kodykebab/firekeeper/internal/compose"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	// unknownNeed is the least limit for a container that had none.
	unknownNeed = 512 << 20
)

// anonymousVolume is the name of a volume that nobody named.
var anonymousVolume = regexp.MustCompile(`^[0-9a-f]{64}$`)

// conversionDraft describes containers of Firekeeper with the settings of the existing ones in a stack.
type conversionDraft struct {
	stack     store.Stack
	workloads []store.Workload
	settings  map[string]model.ContainerSettings // by the ID of the container
	peaks     map[string]int64                   // by the ID of the workload
	saved     map[string][]byte                  // every secret that exists
	secrets   map[string][]byte                  // the ones that this draft uses
	notes     []string
	problems  []string
}

func (d *conversionDraft) note(name, format string, values ...any) {
	d.notes = append(d.notes, name+": "+fmt.Sprintf(format, values...))
}

// convert replaces the existing containers in the workloads. An empty target means that there is none to choose.
func (d *conversionDraft) convert(target string) {
	readOnly := map[string]bool{}
	for index := range d.workloads {
		if intent := &d.workloads[index].Intent; intent.TakesOver() {
			d.convertOne(intent, d.settings[takeoverID(*intent)], readOnly)
		}
	}
	for index := range d.workloads {
		if intent := &d.workloads[index].Intent; intent.Replaces != "" {
			d.addDependencies(intent, d.settings[intent.Replaces])
		}
	}
	slices.SortFunc(d.stack.Volumes, func(a, b model.Volume) int { return strings.Compare(a.Name, b.Name) })
	d.addBackup(target, readOnly)
}

// addBackup leaves out what no container of the stack can change, such as a collection of films.
func (d *conversionDraft) addBackup(target string, readOnly map[string]bool) {
	var unchanged []string
	for _, volume := range d.stack.Volumes {
		if readOnly[volume.Name] {
			unchanged = append(unchanged, volume.Name)
		}
	}
	if len(unchanged) == len(d.stack.Volumes) {
		return
	}
	if target == "" {
		d.problems = append(d.problems, "its data needs a backup first. Add a backup target, or name one if there are several")
		return
	}
	policy := manifest.DefaultBackup(target)
	policy.Exclude = unchanged
	d.stack.Backup = &policy
	d.notes = append(d.notes, "the stack gets a backup to "+target+" now, and then one each day at "+policy.At)
	if len(unchanged) > 0 {
		d.notes = append(d.notes, "the backups leave out "+strings.Join(unchanged, " and ")+", because the stack only reads it")
	}
}

func (d *conversionDraft) convertOne(intent *model.Intent, settings model.ContainerSettings, readOnly map[string]bool) {
	for _, problem := range settings.Problems {
		d.problems = append(d.problems, intent.Name+": "+problem)
	}
	container := settings.Container
	container.LAN = intent.Container.LAN
	container.Isolate = !container.LAN && len(d.workloads) > 1 // the containers of a stack find each other only then
	container.Environment = maps.Clone(container.Environment)
	for _, name := range slices.Sorted(maps.Keys(container.Environment)) {
		if text := container.Environment[name].Text; compose.IsSecret(name, text) {
			container.Environment[name] = model.Value{Secret: d.secret(intent.Name, name, []byte(text))}
		}
	}
	if slices.ContainsFunc(slices.Concat(container.Command, container.Arguments), func(part string) bool { return compose.IsSecret(part, part) }) {
		d.note(intent.Name, "its command can contain a secret. Everybody who sees the stack can read it")
	}
	container.MemoryBytes = d.memory(*intent, container.MemoryBytes)
	for _, mounted := range settings.Mounts {
		if len(mounted.File) > 0 {
			container.Mounts = append(container.Mounts, model.Mount{Secret: d.secret(intent.Name, path.Base(mounted.Path), mounted.File), Path: mounted.Path, ReadOnly: true})
			continue
		}
		name := d.volume(intent.Name, settings.Project, mounted)
		container.Mounts = append(container.Mounts, model.Mount{Volume: name, Path: mounted.Path, ReadOnly: mounted.ReadOnly})
		before, seen := readOnly[name]
		readOnly[name] = mounted.ReadOnly && (before || !seen)
	}
	intent.Container, intent.Replaces = &container, settings.ID
	if settings.StopTimeout > 0 && intent.StopTimeout == model.Duration(model.DefaultContainerStopTimeout) {
		intent.StopTimeout = settings.StopTimeout
	}
	d.addHealth(intent, settings)
	for _, note := range settings.Notes {
		d.note(intent.Name, "%s", note)
	}
	d.noteNetwork(*intent, settings)
}

// memory returns a limit for a container, because every container of Firekeeper has one.
func (d *conversionDraft) memory(intent model.Intent, limit int64) int64 {
	known := limit > 0
	if !known {
		limit = max(unknownNeed, 2*d.peaks[intent.WorkloadID])
	}
	mebibytes := (limit + 1<<20 - 1) >> 20 // a manifest can write every whole number of them
	if !known {
		d.note(intent.Name, "it had no memory limit, and gets %d MiB now", mebibytes)
	}
	return mebibytes << 20
}

func (d *conversionDraft) addHealth(intent *model.Intent, settings model.ContainerSettings) {
	switch {
	case intent.Health != nil:
		return
	case settings.ImageHealth:
		intent.Health = &model.HealthCheck{Kind: model.HealthRuntime, Interval: model.Duration(15 * time.Second), Timeout: model.Duration(2 * time.Second), Failures: 3}
		return
	}
	intent.Health = compose.PageCheck(settings.HealthCommand)
	switch {
	case intent.Health != nil:
		d.note(intent.Name, "Firekeeper asks for the page %s on the port %d, as its own health check did", intent.Health.Path, intent.Health.Port)
	case settings.HealthCommand != "":
		d.note(intent.Name, "its own health check is gone, because Firekeeper checks a page, a port, or with the command in the image")
	default:
		d.note(intent.Name, "it has no health check, so Firekeeper only sees if it runs, and not if it works")
	}
}

func (d *conversionDraft) noteNetwork(intent model.Intent, settings model.ContainerSettings) {
	if intent.Isolated() {
		d.note(intent.Name, "it cannot connect to your local network any more. Set `lan: true` if it must")
	}
	var strangers []string
	for id, name := range settings.Neighbors {
		if _, together := d.settings[id]; !together {
			strangers = append(strangers, strings.TrimPrefix(name, "/"))
		}
	}
	if len(strangers) > 0 {
		slices.Sort(strangers)
		d.note(intent.Name, "it shares a network with containers outside the stack: %s. They do not reach each other by name any more", strings.Join(strangers, ", "))
	}
	lost := slices.DeleteFunc(slices.Clone(settings.Names), func(name string) bool { return name == intent.Name })
	if len(settings.Neighbors) > 0 && len(lost) > 0 {
		d.note(intent.Name, "other containers reach it as %s, and no longer as %s. Change the settings that use the old name", intent.Name, strings.Join(lost, " and "))
	}
}

// addDependencies translates the services of compose into the workloads that took their place.
func (d *conversionDraft) addDependencies(intent *model.Intent, settings model.ContainerSettings) {
	if intent.DependsOn != nil {
		return
	}
	for _, other := range d.workloads {
		for _, service := range d.settings[other.Intent.Replaces].Names {
			condition, needed := settings.DependsOn[service]
			if !needed || other.Intent.Name == intent.Name {
				continue
			}
			if intent.DependsOn == nil {
				intent.DependsOn = map[string]model.Condition{}
			}
			if other.Intent.Health == nil {
				condition = model.ConditionStarted
			}
			intent.DependsOn[other.Intent.Name] = condition
		}
	}
}

// secret returns the name of a secret with this value. Two settings with the same value share one.
func (d *conversionDraft) secret(workload, setting string, value []byte) string {
	for _, name := range slices.Sorted(maps.Keys(d.secrets)) {
		if bytes.Equal(d.secrets[name], value) {
			return name
		}
	}
	name := compose.FreeName(compose.SecretName(d.stack.Name, workload, setting), compose.MaximumSecretName, func(name string) bool {
		saved, exists := d.saved[name]
		return d.secrets[name] != nil || exists && !bytes.Equal(saved, value)
	})
	d.secrets[name] = value
	return name
}

// volume returns the name of the volume with the data of a mount. Two mounts of one place share it.
func (d *conversionDraft) volume(workload, project string, mounted model.OldMount) string {
	wanted := mounted.Volume
	for _, known := range d.stack.Volumes {
		if known.Directory == wanted.Directory && known.Existing == wanted.Existing {
			return known.Name
		}
	}
	base := workload + "-" + path.Base(mounted.Path)
	if name := wanted.Existing; name != "" && !anonymousVolume.MatchString(name) {
		base = strings.TrimPrefix(strings.TrimPrefix(name, project+"_"), project+"-")
	}
	wanted.Name = compose.FreeName(validName(base), maximumWorkloadName, func(name string) bool {
		return slices.ContainsFunc(d.stack.Volumes, func(known model.Volume) bool { return known.Name == name })
	})
	d.stack.Volumes = append(d.stack.Volumes, wanted)
	return wanted.Name
}

// Compare by container path and storage identity. A manifest may rename a volume.
func (d *conversionDraft) keepsWritableMounts(intent model.Intent) bool {
	original := map[string]model.Volume{}
	for _, mount := range d.settings[intent.Replaces].Mounts {
		if !mount.ReadOnly {
			original[mount.Path] = mount.Volume
		}
	}
	for _, mount := range intent.Container.Mounts {
		if mount.ReadOnly {
			continue
		}
		volume, ok := original[mount.Path]
		if !ok {
			return false
		}
		volume.Name = mount.Volume
		if !slices.Contains(intent.Volumes, volume) {
			return false
		}
		delete(original, mount.Path)
	}
	return len(original) == 0
}

// newSecrets returns the ones that do not exist yet and that the stack uses.
func (d *conversionDraft) newSecrets(stack manifest.Stack) []string {
	var names []string
	for _, workload := range stack.Workloads {
		for _, name := range workload.Intent.SecretNames() {
			_, exists := d.saved[name]
			if _, known := d.secrets[name]; known && !exists && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names
}
