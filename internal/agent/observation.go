package agent

import (
	"context"
	"reflect"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/observe"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	// inventoryInterval is shorter than the scan interval, so each regular scan is sent.
	inventoryInterval = 20 * time.Second
	// overlap repeats the minutes that the controller may have lost in a crash.
	overlap = 2 * time.Minute
	// maximumMetrics is the size of the samples in one message.
	maximumMetrics = 256 << 10
	managedTimeout = 5 * time.Second
)

// sentObservation is what a session already told the controller about its host.
type sentObservation struct {
	inventory   observe.Inventory
	inventoryAt time.Time
	sample      time.Time
	minutes     time.Time // the end of the last minute
	sleeps      time.Time // the end of the last sleep
	wakes       time.Time // the last wake
}

func (s *session) sendObservation() error {
	if s.challenge == nil {
		return nil
	}
	if err := s.sendInventory(); err != nil {
		return err
	}
	return s.sendMetrics()
}

func (s *session) sendInventory() error {
	inventory, last := s.observer.Inventory(), s.sent.inventory
	if inventory.SampledAt.IsZero() || inventory.SampledAt.Equal(last.SampledAt) {
		return nil
	}
	same := reflect.DeepEqual(inventory.Workloads, last.Workloads) && reflect.DeepEqual(inventory.Failed, last.Failed)
	if same && time.Since(s.sent.inventoryAt) < inventoryInterval {
		return nil
	}
	message := &pb.Inventory{Challenge: s.challenge, SampleAge: durationpb.New(model.Age(inventory.SampledAt)), FailedRuntimes: inventory.Failed}
	message.TruncatedDirectories = inventory.TruncatedDirectories
	for _, d := range inventory.Directories {
		message.Directories = append(message.Directories, &pb.DirectoryUsage{Directory: d.Directory, AllocatedBytes: d.Bytes, SampleAge: wire.AgeOf(d.At.Round(0))})
	}
	for _, d := range inventory.Devices {
		message.Devices = append(message.Devices, &pb.StorageDevice{Name: d.Name, Medium: d.Medium, State: d.State, CapacityBytes: d.CapacityBytes})
	}
	for _, m := range inventory.Mounts {
		message.Mounts = append(message.Mounts, &pb.MountedFilesystem{Source: m.Source, Directory: m.Directory, Filesystem: m.Filesystem, Device: m.Device, TotalBytes: m.TotalBytes, FreeBytes: m.FreeBytes, ReadOnly: m.ReadOnly})
	}
	for _, workload := range inventory.Workloads {
		message.Workloads = append(message.Workloads, wire.FromDiscovered(workload))
	}
	s.sent.inventory, s.sent.inventoryAt = inventory, time.Now()
	return s.send(&pb.SessionRequest{Message: &pb.SessionRequest_Inventory{Inventory: message}})
}

// sendMetrics sends the last sample, and each minute that the controller does not have.
func (s *session) sendMetrics() error {
	message, size := &pb.Metrics{}, 0
	flush := func() error {
		if len(message.Samples)+len(message.Sleeps)+len(message.Wakes) == 0 {
			return nil
		}
		full := message
		message, size = &pb.Metrics{}, 0
		return s.send(&pb.SessionRequest{Message: &pb.SessionRequest_Metrics{Metrics: full}})
	}
	add := func(sample observe.Sample, resolution pb.Resolution) error {
		if size += len(sample.Content); size > maximumMetrics {
			if err := flush(); err != nil {
				return err
			}
		}
		message.Samples = append(message.Samples, &pb.MetricSample{Age: durationpb.New(model.Age(sample.At)), Resolution: resolution, Content: sample.Content})
		return nil
	}
	minutes, sleeps := s.observer.History(s.sent.minutes)
	for _, sleep := range sleeps {
		if sleep.To.After(s.sent.sleeps) {
			message.Sleeps = append(message.Sleeps, &pb.SleepPeriod{FromAge: durationpb.New(model.Age(sleep.From)), ToAge: durationpb.New(model.Age(sleep.To))})
			s.sent.sleeps = sleep.To
		}
	}
	for _, wake := range s.engine.Wakes(s.sent.wakes) {
		message.Wakes = append(message.Wakes, &pb.WorkloadWake{Id: wake.ID, WorkloadId: wake.WorkloadID, Age: durationpb.New(model.Age(wake.At)), Took: durationpb.New(wake.Took)})
		s.sent.wakes = wake.At
	}
	for _, minute := range minutes {
		if err := add(minute, pb.Resolution_RESOLUTION_MINUTE); err != nil {
			return err
		}
		s.sent.minutes = minute.At.Add(time.Minute)
	}
	if live := s.observer.Live(); live.At.After(s.sent.sample) {
		if err := add(live, pb.Resolution_RESOLUTION_TEN_SECONDS); err != nil {
			return err
		}
		s.sent.sample = live.At
	}
	return flush()
}

// managed returns the workloads of Firekeeper with what the sampler needs.
func (a *Agent) managed() []observe.Target {
	ctx, cancel := context.WithTimeout(context.Background(), managedTimeout)
	defer cancel()
	workloads, err := a.store.Workloads(ctx)
	if err != nil {
		a.log.Error("cannot read the workloads to sample", "error", err)
		return nil
	}
	statuses, _ := a.engine.Statuses()
	var targets []observe.Target
	for _, workload := range workloads {
		if workload.Finished {
			continue
		}
		instance := statuses[workload.Intent.WorkloadID].Instance
		target := observe.Target{
			ID: workload.Intent.WorkloadID, Running: instance.State == model.ObservedRunning || instance.State == model.ObservedPaused,
			ProcessID: instance.ProcessID, StartedAt: instance.StartedAt,
			Idles: workload.Intent.FreezeAfter > 0 && workload.Intent.Desired == model.DesiredRunning, Asleep: a.engine.Asleep(workload.Intent.WorkloadID),
		}
		if workload.Intent.IsVM() {
			target.DomainUUID = workload.Intent.Domain()
		}
		if workload.Intent.TakesOver() {
			target.ContainerID, target.HostNetwork = workload.Intent.Container.Existing.ID, instance.HostNetwork
		}
		targets = append(targets, target)
	}
	return targets
}
