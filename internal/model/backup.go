package model

import "time"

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
