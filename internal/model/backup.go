package model

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// S3Target is a bucket of an S3-compatible store.
type S3Target struct {
	Endpoint  string `json:"endpoint"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix,omitempty"`
	Region    string `json:"region,omitempty"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key,omitempty"`
}

// SFTPTarget is a directory on an SSH server.
type SFTPTarget struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	Directory  string `json:"directory"`
	PrivateKey string `json:"private_key,omitempty"`
	// HostKey is the public key of the server, such as "ssh-ed25519 AAAA...".
	HostKey string `json:"host_key"`
}

// Keep says how many backups stay. The newest one always stays.
type Keep struct {
	Daily   int `json:"daily"`
	Weekly  int `json:"weekly"`
	Monthly int `json:"monthly"`
}

// Backup is one complete backup of a stack.
type Backup struct {
	ID        string    `json:"id"`
	At        time.Time `json:"at"`
	Files     int64     `json:"files"`
	SizeBytes int64     `json:"size_bytes"`
	Volumes   []string  `json:"volumes,omitempty"`
	Dumps     []string  `json:"dumps,omitempty"`
}

// BackupFiles is the list of a directory in a backup, directories first.
type BackupFiles struct {
	Files     []BackupFile `json:"files"`
	Truncated bool         `json:"truncated,omitempty"`
}

// BackupFile is an entry of a directory in a backup.
type BackupFile struct {
	Name       string         `json:"name"`
	Kind       BackupFileKind `json:"kind"`
	SizeBytes  int64          `json:"size_bytes"`
	ModifiedAt time.Time      `json:"modified_at"`
}

// BackupFileKind says what a user can do with an entry.
type BackupFileKind string

const (
	BackupFileDirectory BackupFileKind = "DIRECTORY"
	BackupFileFile      BackupFileKind = "FILE"
	// BackupFileOther has no content to download, such as a symbolic link.
	BackupFileOther BackupFileKind = "OTHER"
)

// BackupTarget is a place for backups. One of its parts is set.
type BackupTarget struct {
	Directory *DirectoryTarget `json:"directory,omitempty"`
	S3        *S3Target        `json:"s3,omitempty"`
	SFTP      *SFTPTarget      `json:"sftp,omitempty"`
}

// DirectoryTarget is a directory on a node of the cluster.
type DirectoryTarget struct {
	NodeID         string `json:"node_id"`
	Directory      string `json:"directory"`
	FilesystemUUID string `json:"filesystem_uuid"`
}

// BackupPolicy is what a manifest says about the backups of a stack.
type BackupPolicy struct {
	Target string `json:"target"`
	// At is the local time of the node, such as "03:00".
	At          string   `json:"at"`
	Exclude     []string `json:"exclude,omitempty"`
	Keep        Keep     `json:"keep"`
	FreezeLimit Duration `json:"freeze_limit"`
	// Dumps holds the commands by the name of their workload.
	Dumps map[string][]string `json:"dumps,omitempty"`
	// SkipCheck switches the weekly check of the newest backup off.
	SkipCheck bool `json:"skip_check,omitempty"`
}

// BackupRepository is the encrypted store of one stack in a target. One of Node, S3 and SFTP is set.
type BackupRepository struct {
	// Path is the place inside the target.
	Path     string      `json:"path"`
	Password string      `json:"password"`
	Node     *BackupNode `json:"node,omitempty"`
	S3       *S3Target   `json:"s3,omitempty"`
	SFTP     *SFTPTarget `json:"sftp,omitempty"`
}

// BackupNode is the node that keeps a repository in one of its directories.
type BackupNode struct {
	Key       []byte   `json:"key"`
	Addresses []string `json:"addresses"`
}

// BackupPlan is everything that one node does for backups.
type BackupPlan struct {
	Stacks   []StackBackup    `json:"stacks,omitempty"`
	Kept     []KeptRepository `json:"kept,omitempty"`
	Requests []BackupRequest  `json:"requests,omitempty"`
}

// StackBackup says how a node backs up one of its stacks.
type StackBackup struct {
	Stack       string           `json:"stack"`
	Repository  BackupRepository `json:"repository"`
	At          string           `json:"at"`
	Keep        Keep             `json:"keep"`
	FreezeLimit Duration         `json:"freeze_limit"`
	Volumes     []Volume         `json:"volumes,omitempty"`
	// Dumps holds the commands by the name of their workload.
	Dumps    map[string][]string `json:"dumps,omitempty"`
	Manifest string              `json:"manifest"`
	// SkipCheck switches the weekly check of the newest backup off.
	SkipCheck bool `json:"skip_check,omitempty"`
}

// Digest names this version of the plan.
func (s StackBackup) Digest() string {
	content, err := json.Marshal(s)
	if err != nil {
		panic(err) // the type has no value that JSON cannot hold
	}
	return fmt.Sprintf("%x", sha256.Sum256(content))
}

// KeptRepository is a repository in a directory of this node, and the nodes that may use it.
type KeptRepository struct {
	Path     string   `json:"path"`
	Volume   Volume   `json:"volume"`
	NodeKeys [][]byte `json:"node_keys"`
}

// BackupAction is what a user asks for.
type BackupAction string

const (
	BackupCreate BackupAction = "BACKUP"
	// BackupRestore puts the volumes of a stack back.
	BackupRestore BackupAction = "RESTORE"
	// BackupExtract restores into an empty directory.
	BackupExtract BackupAction = "EXTRACT"
	// BackupDiscard deletes the data that a restore replaced.
	BackupDiscard BackupAction = "DISCARD"
	// BackupTry checks the newest backup with copies of the containers.
	BackupTry BackupAction = "CHECK"
)

// BackupRequest is one request of a user. The agent carries it out once.
type BackupRequest struct {
	ID         string           `json:"id"`
	Action     BackupAction     `json:"action"`
	Stack      string           `json:"stack"`
	Repository BackupRepository `json:"repository"`
	BackupID   string           `json:"backup_id,omitempty"`
	Volumes    []Volume         `json:"volumes,omitempty"`
	// Node and Directory are the new place of an extract.
	Node      string `json:"node,omitempty"`
	Directory string `json:"directory,omitempty"`
}

// Without returns the plan without everything that uses the volumes of a restore.
func (p BackupPlan) Without(restore BackupRequest) BackupPlan {
	shares := func(volumes []Volume) bool {
		return slices.ContainsFunc(volumes, func(volume Volume) bool {
			return slices.ContainsFunc(restore.Volumes, func(restored Volume) bool { return restored.Place() == volume.Place() })
		})
	}
	held := map[string]bool{restore.Stack: true}
	for _, stack := range p.Stacks {
		held[stack.Stack] = held[stack.Stack] || shares(stack.Volumes)
	}
	p.Stacks = slices.DeleteFunc(slices.Clone(p.Stacks), func(stack StackBackup) bool { return held[stack.Stack] })
	p.Requests = slices.DeleteFunc(slices.Clone(p.Requests), func(request BackupRequest) bool { return held[request.Stack] || shares(request.Volumes) })
	return p
}

// BackupReport is what a node knows about its backups.
type BackupReport struct {
	Statuses []BackupStatus        `json:"statuses,omitempty"`
	Requests []BackupRequestStatus `json:"requests,omitempty"`
}

// BackupStatus is the state of one repository. Times are by the clock of the node.
type BackupStatus struct {
	Path string `json:"path"`
	// Running is set while the node works on this repository.
	Running  BackupAction `json:"running,omitempty"`
	Since    time.Time    `json:"since,omitzero"`
	FailedAt time.Time    `json:"failed_at,omitzero"`
	// FailedPlan is the digest of the plan that failed. Another plan gets a new chance at once.
	FailedPlan string `json:"failed_plan,omitempty"`
	// Error is why the last run failed.
	Error  string    `json:"error,omitempty"`
	NextAt time.Time `json:"next_at,omitzero"`
	// ReplacedAt is set while the volumes still hold the data that a restore replaced.
	ReplacedAt time.Time `json:"replaced_at,omitzero"`
	// Backups are all complete backups, the newest first.
	Backups []Backup `json:"backups,omitempty"`
	// Check is the last try to start the apps from a backup.
	Check *BackupCheck `json:"check,omitempty"`
}

// BackupCheck is the result of a restore into a directory of its own.
type BackupCheck struct {
	At       time.Time `json:"at"`
	BackupID string    `json:"backup_id"`
	// Error is empty when all containers worked.
	Error string `json:"error,omitempty"`
	// NoRoom means that the node had too little memory or disk to try.
	NoRoom bool `json:"no_room,omitempty"`
}

// BackupRequestStatus is the progress of a request.
type BackupRequestStatus struct {
	ID    string `json:"id"`
	Done  bool   `json:"done,omitempty"`
	Error string `json:"error,omitempty"`
}
