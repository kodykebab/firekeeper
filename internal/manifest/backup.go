package manifest

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// The defaults of `backup`.
var defaultKeep = model.Keep{Daily: 7, Weekly: 4, Monthly: 6}

const (
	defaultBackupTime  = "03:00"
	defaultFreezeLimit = 10 * time.Minute
)

type backup struct {
	Target      string   `yaml:"target"`
	At          string   `yaml:"at,omitempty"`
	Exclude     []string `yaml:"exclude,omitempty"`
	Keep        *keep    `yaml:"keep,omitempty"`
	FreezeLimit duration `yaml:"freeze_limit,omitempty"`
	Check       *bool    `yaml:"check,omitempty"`
}

type keep struct {
	Daily   int `yaml:"daily"`
	Weekly  int `yaml:"weekly"`
	Monthly int `yaml:"monthly"`
}

type workloadBackup struct {
	Dump []string `yaml:"dump"`
}

// DefaultBackup returns the policy of a manifest that names only the target.
func DefaultBackup(target string) model.BackupPolicy {
	return model.BackupPolicy{Target: target, At: defaultBackupTime, Keep: defaultKeep, FreezeLimit: model.Duration(defaultFreezeLimit)}
}

func (d document) backupPolicy() (*model.BackupPolicy, error) {
	var dumps map[string][]string
	for name, workload := range d.Workloads {
		switch {
		case workload.Backup == nil:
		case d.Backup == nil:
			return nil, fmt.Errorf("workloads.%s.backup: the stack needs `backup` with a target", name)
		case workload.Container == nil || workload.Task != nil:
			return nil, fmt.Errorf("workloads.%s.backup: dump needs a container that runs all the time", name)
		case len(workload.Backup.Dump) == 0 || workload.Backup.Dump[0] == "":
			return nil, fmt.Errorf("workloads.%s.backup: dump needs a command", name)
		default:
			if dumps == nil {
				dumps = map[string][]string{}
			}
			dumps[name] = workload.Backup.Dump
		}
	}
	if d.Backup == nil {
		return nil, nil
	}
	policy := DefaultBackup(d.Backup.Target)
	policy.Exclude, policy.Dumps = slices.Sorted(slices.Values(d.Backup.Exclude)), dumps
	policy.SkipCheck = d.Backup.Check != nil && !*d.Backup.Check
	if d.Backup.At != "" {
		policy.At = d.Backup.At
	}
	if d.Backup.FreezeLimit != 0 {
		policy.FreezeLimit = model.Duration(d.Backup.FreezeLimit)
	}
	if d.Backup.Keep != nil {
		policy.Keep = model.Keep(*d.Backup.Keep)
	}
	if !namePattern.MatchString(policy.Target) {
		return nil, errors.New("backup.target must name a backup target")
	}
	if at, err := time.Parse("15:04", policy.At); err != nil || at.Format("15:04") != policy.At {
		return nil, fmt.Errorf("backup.at: %q is not a time such as 03:00", policy.At)
	}
	if policy.Keep.Daily < 0 || policy.Keep.Weekly < 0 || policy.Keep.Monthly < 0 {
		return nil, errors.New("backup.keep must not be negative")
	}
	for index, name := range policy.Exclude {
		if _, declared := d.Volumes[name]; !declared || index > 0 && policy.Exclude[index-1] == name {
			return nil, fmt.Errorf("backup.exclude: %q is not a declared volume, or it appears twice", name)
		}
	}
	return &policy, nil
}

func (d *document) exportBackup(policy *model.BackupPolicy) {
	if policy == nil {
		return
	}
	kept := keep(policy.Keep)
	d.Backup = &backup{Target: policy.Target, At: policy.At, Exclude: policy.Exclude, Keep: &kept, FreezeLimit: duration(policy.FreezeLimit)}
	if policy.SkipCheck {
		d.Backup.Check = new(bool)
	}
	for name, command := range policy.Dumps {
		if workload, found := d.Workloads[name]; found {
			workload.Backup = &workloadBackup{Dump: command}
			d.Workloads[name] = workload
		}
	}
}
