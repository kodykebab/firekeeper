package observe

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kodykebab/firekeeper/internal/metrics"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	discoveryInterval = 30 * time.Second
	discoveryTimeout  = 10 * time.Second
	// minimumPause joins the events of a busy moment.
	minimumPause = time.Second
	// maximumDiscovered bounds the list of one node.
	maximumDiscovered = 256
	minutesKept       = 24 * 60
	sleepsKept        = 100
)

// Observer finds the existing workloads of a host and samples the metrics. It changes nothing.
type Observer struct {
	options Options
	sampler sampler
	refresh chan struct{}

	mutex     sync.Mutex
	inventory Inventory
	observed  map[string]bool
	live      Sample
	minute    metrics.Average
	history   []Sample
	sleeps    []Sleep
}

// Options are the parts that an observer works with.
type Options struct {
	Authority string
	Runtimes  []*Runtime
	Domains   Domains // nil without libvirt
	// Managed returns the workloads of Firekeeper itself.
	Managed            func() []Target
	MeasureDirectories func(context.Context, *Inventory)
	Log                *slog.Logger
	// Changed runs after each new inventory and each sample. It must not block.
	Changed func()
}

// DirectoryUsage describes one managed directory. Bytes is absent after an incomplete scan.
type DirectoryUsage struct {
	Directory string
	At        time.Time
	Bytes     *int64
}

// Inventory describes a host and its unmanaged workloads.
type Inventory struct {
	Directories          []DirectoryUsage
	TruncatedDirectories bool
	// SampledAt is the start of the scan. Zero means that no scan is complete.
	SampledAt time.Time
	Workloads []model.Discovered
	Devices   []Device
	Mounts    []Mount
	// Failed names the runtimes that did not answer. Their workloads are missing from the list.
	Failed  []string
	targets []Target
}

// Sample is a frame of metrics.
type Sample struct {
	At time.Time
	// Content is an encoded metrics.Frame.
	Content []byte
}

// Sleep is a period in which the host slept.
type Sleep struct{ From, To time.Time }

// New returns an observer that does nothing until Run.
func New(options Options) *Observer {
	return &Observer{
		options: options, refresh: make(chan struct{}, 1), observed: map[string]bool{},
		sampler: sampler{host: host{"/"}, domains: options.Domains, gpus: newGPUs()},
	}
}

// Run observes until the context ends.
func (o *Observer) Run(ctx context.Context) {
	var workers sync.WaitGroup
	for _, runtime := range o.options.Runtimes {
		workers.Go(func() { o.watch(ctx, runtime) })
	}
	workers.Go(func() { o.discover(ctx) })
	workers.Go(func() { o.measure(ctx) })
	workers.Wait()
}

// Refresh asks for a new scan soon. It never blocks.
func (o *Observer) Refresh() {
	select {
	case o.refresh <- struct{}{}:
	default:
	}
}

// Inventory returns the last scan.
func (o *Observer) Inventory() Inventory {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	return o.inventory
}

// Observe sets the discovered workloads that get metrics.
func (o *Observer) Observe(keys []string) {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	o.observed = map[string]bool{}
	for _, key := range keys {
		o.observed[key] = true
	}
}

// Observes reports whether the container has the level that shows logs.
func (o *Observer) Observes(key string) bool {
	_, _, found := o.container(key)
	return found
}

// Logs copies the output of an observed container. Its ID is the key of the workload.
func (o *Observer) Logs(ctx context.Context, key string, follow bool, tail int, stdout, stderr io.Writer) error {
	runtime, name, found := o.container(key)
	if !found {
		return errors.New("the workload is not observed or not on this host")
	}
	return runtime.logs(ctx, name, follow, tail, stdout, stderr)
}

func (o *Observer) container(key string) (runtime *Runtime, name string, found bool) {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	index := slices.IndexFunc(o.inventory.Workloads, func(workload model.Discovered) bool { return workload.Key == key })
	if index < 0 || !o.observed[key] {
		return nil, "", false
	}
	workload := o.inventory.Workloads[index]
	for _, runtime := range o.options.Runtimes {
		if runtime.name == workload.Runtime {
			return runtime, workload.Name, true
		}
	}
	return nil, "", false
}

// Live returns the last sample. Its time is zero before the first one.
func (o *Observer) Live() Sample {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	return o.live
}

// History returns the 1-minute averages and the sleep periods that end after a time.
func (o *Observer) History(after time.Time) ([]Sample, []Sleep) {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	minutes := slices.DeleteFunc(slices.Clone(o.history), func(minute Sample) bool { return !minute.At.Add(time.Minute).After(after) })
	sleeps := slices.DeleteFunc(slices.Clone(o.sleeps), func(sleep Sleep) bool { return !sleep.To.After(after) })
	return minutes, sleeps
}

func (o *Observer) watch(ctx context.Context, runtime *Runtime) {
	for ctx.Err() == nil {
		if err := runtime.watch(ctx, o.Refresh); err != nil && ctx.Err() == nil {
			o.options.Log.Debug("the event stream ended", "runtime", runtime.name, "error", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(discoveryInterval):
		}
	}
}

func (o *Observer) discover(ctx context.Context) {
	for ctx.Err() == nil {
		inventory := o.scan(ctx)
		o.mutex.Lock()
		o.inventory = inventory
		o.mutex.Unlock()
		o.options.Changed()
		select {
		case <-ctx.Done():
			return
		case <-time.After(minimumPause):
		}
		select {
		case <-ctx.Done():
		case <-o.refresh:
		case <-time.After(discoveryInterval - minimumPause):
		}
	}
}

func (o *Observer) scan(ctx context.Context) Inventory {
	inventory := Inventory{SampledAt: time.Now()}
	o.sampler.host.storage(&inventory)
	if o.options.MeasureDirectories != nil {
		o.options.MeasureDirectories(ctx, &inventory)
	}
	var all []found
	add := func(name string, list func(context.Context) ([]found, error)) {
		ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
		defer cancel()
		workloads, err := list(ctx)
		if err != nil {
			if ctx.Err() == nil {
				o.options.Log.Warn("a runtime did not answer", "runtime", name, "error", err)
			}
			inventory.Failed = append(inventory.Failed, name)
			return
		}
		all = append(all, workloads...)
	}
	takenOver := map[string]bool{}
	for _, target := range o.options.Managed() {
		takenOver[target.ContainerID] = true
	}
	for _, runtime := range o.options.Runtimes {
		add(runtime.name, func(ctx context.Context) ([]found, error) { return runtime.list(ctx, o.options.Authority, takenOver) })
	}
	if o.options.Domains != nil {
		add(domainRuntime, o.domains)
	}
	slices.SortFunc(all, func(a, b found) int { return strings.Compare(a.Runtime+"\x00"+a.Name, b.Runtime+"\x00"+b.Name) })
	if len(all) > maximumDiscovered {
		o.options.Log.Warn("the host has too many workloads, so the list is cut", "found", len(all), "limit", maximumDiscovered)
		all = all[:maximumDiscovered]
	}
	for _, workload := range all {
		inventory.Workloads = append(inventory.Workloads, workload.Discovered)
		inventory.targets = append(inventory.targets, Target{
			ID: workload.Key, Running: workload.State == model.ObservedRunning, ProcessID: workload.processID,
			DomainUUID: workload.domainUUID, StartedAt: workload.StartedAt, HostNetwork: workload.hostNetwork,
		})
	}
	return inventory
}

// domains lists the domains that no stack binds.
func (o *Observer) domains(ctx context.Context) ([]found, error) {
	list, err := o.options.Domains.List(ctx)
	if err != nil {
		return nil, err
	}
	managed := map[string]bool{}
	for _, target := range o.options.Managed() {
		managed[target.DomainUUID] = true
	}
	var result []found
	for _, domain := range list {
		if !managed[domain.UUID] {
			result = append(result, domain.describe())
		}
	}
	return result, nil
}

// measure takes a sample every ten seconds and joins the samples of each minute.
func (o *Observer) measure(ctx context.Context) {
	ticker := time.NewTicker(metrics.Interval)
	defer ticker.Stop()
	last := time.Now()
	for {
		now := time.Now()
		o.record(last, now, o.sampler.sample(ctx, o.targets()))
		last = now
		o.options.Changed()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (o *Observer) targets() []Target {
	targets := o.options.Managed()
	o.mutex.Lock()
	defer o.mutex.Unlock()
	for _, target := range o.inventory.targets {
		if o.observed[target.ID] {
			targets = append(targets, target)
		}
	}
	return targets
}

func (o *Observer) record(last, now time.Time, frame metrics.Frame) {
	content, err := frame.Encode()
	if err != nil {
		o.options.Log.Error("cannot encode a sample", "error", err)
		return
	}
	o.mutex.Lock()
	defer o.mutex.Unlock()
	// Only the wall clock runs while the host sleeps.
	if wall(last, now)-now.Sub(last) > maximumStep {
		o.sleeps = append(o.sleeps, Sleep{From: last.Round(0), To: now.Round(0)})
		o.sleeps = o.sleeps[max(0, len(o.sleeps)-sleepsKept):]
	}
	previous := o.live.At
	if !previous.IsZero() && previous.Unix()/60 != now.Unix()/60 {
		o.closeMinute(previous)
	}
	o.minute.Add(frame)
	o.live = Sample{At: now, Content: content}
}

func (o *Observer) closeMinute(at time.Time) {
	frame := o.minute.Frame()
	sizes := metrics.Set{}
	for _, d := range o.inventory.Directories {
		if d.Bytes != nil && d.At.Truncate(time.Minute).Equal(at.Truncate(time.Minute)) {
			sizes[metrics.DirectoryKey(d.Directory)] = metrics.Value(float64(*d.Bytes))
		}
	}
	if len(sizes) > 0 {
		frame[metrics.Directories] = sizes
	}
	content, err := frame.Encode()
	o.minute = metrics.Average{}
	if err != nil {
		o.options.Log.Error("cannot encode a minute", "error", err)
		return
	}
	o.history = append(o.history, Sample{At: at.Round(0).Truncate(time.Minute), Content: content})
	if extra := len(o.history) - minutesKept; extra > 0 {
		o.history = slices.Clone(o.history[extra:])
	}
}
