package model

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// VM is either an existing libvirt domain or a new one.
type VM struct {
	DomainUUID string `json:"domain_uuid,omitempty"`
	New        *NewVM `json:"new,omitempty"`
}

// NewVM is a VM that the agent creates from a cloud image.
type NewVM struct {
	// Image is the URL of a disk in the format qcow2. The agent downloads it once, for a new disk.
	Image string `json:"image"`
	// SHA256 is the checksum of the image. It can be empty for a URL with TLS.
	SHA256      string `json:"sha256,omitempty"`
	MemoryBytes int64  `json:"memory_bytes"`
	CPUs        int    `json:"cpus"`
	DiskBytes   int64  `json:"disk_bytes"`
	// Network is a libvirt network of the node.
	Network string `json:"network"`
	// Keys are the public SSH keys of the first user. Later changes have no effect.
	Keys []string `json:"keys"`
}

// images are the short names of cloud images for x86-64. The URLs always have the newest version.
var images = map[string]string{
	"arch":         "https://geo.mirror.pkgbuild.com/images/latest/Arch-Linux-x86_64-cloudimg.qcow2",
	"debian-13":    "https://cloud.debian.org/images/cloud/trixie/latest/debian-13-genericcloud-amd64.qcow2",
	"ubuntu-24.04": "https://cloud-images.ubuntu.com/releases/24.04/release/ubuntu-24.04-server-cloudimg-amd64.img",
	"ubuntu-26.04": "https://cloud-images.ubuntu.com/releases/26.04/release/ubuntu-26.04-server-cloudimg-amd64.img",
}

// ImageURL returns the URL behind a short name, or the text itself.
func ImageURL(image string) string {
	if known, found := images[image]; found {
		return known
	}
	return image
}

var (
	checksum    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	networkName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)
	loginName   = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
)

// Domain returns the UUID of the libvirt domain. A new VM has the ID of its workload.
func (i Intent) Domain() string {
	if i.VM.New != nil {
		return i.WorkloadID
	}
	return i.VM.DomainUUID
}

// DiskName returns the name of the libvirt volume with the disk of a new VM.
func (i Intent) DiskName() string { return i.Stack + "." + i.Name + ".qcow2" }

// CreatesVM reports whether the agent creates and deletes the VM.
func (i Intent) CreatesVM() bool { return i.VM != nil && i.VM.New != nil }

// Definition names the settings that need a new definition of the domain.
func (v NewVM) Definition() string {
	content, err := json.Marshal(NewVM{MemoryBytes: v.MemoryBytes, CPUs: v.CPUs, DiskBytes: v.DiskBytes, Network: v.Network})
	if err != nil {
		panic(err) // the type has no value that JSON cannot hold
	}
	return ContentHash(content)
}

// VMProblem returns what is wrong with a VM, or nil.
func (i Intent) VMProblem() error {
	if (i.VM.New == nil) == (i.VM.DomainUUID == "") {
		return errors.New("a VM is either an existing domain or a new one")
	}
	if i.VM.New == nil {
		return nil
	}
	created := *i.VM.New
	address, err := url.Parse(created.Image)
	switch {
	case err != nil || address.Host == "" || address.User != nil || address.Scheme != "https" && address.Scheme != "http":
		return errors.New("vm.image must be a URL, or one of arch, debian-13, ubuntu-24.04 and ubuntu-26.04")
	case address.Scheme == "http" && created.SHA256 == "":
		return errors.New("vm.image without TLS needs vm.sha256")
	case created.SHA256 != "" && !checksum.MatchString(created.SHA256):
		return errors.New("vm.sha256 must have 64 lowercase hexadecimal digits")
	case created.MemoryBytes < 128<<20 || created.DiskBytes < 1<<30:
		return errors.New("a VM needs at least 128Mi of memory and 1Gi of disk")
	case created.CPUs < 1 || created.CPUs > 256:
		return errors.New("vm.cpus must be from 1 to 256")
	case !networkName.MatchString(created.Network):
		return errors.New("vm.network must be the name of a libvirt network")
	case i.SSH == nil || !loginName.MatchString(i.SSH.User) || i.SSH.User == "root" || len(created.Keys) == 0:
		return errors.New("a new VM needs ssh.user, which is not root, and vm.keys with at least one public key")
	}
	for _, key := range created.Keys {
		if !isPublicKey(key) {
			return errors.New("vm.keys must hold public SSH keys, such as \"ssh-ed25519 AAAA… me@laptop\"")
		}
	}
	return nil
}

// isPublicKey reports whether the text is one line of an authorized_keys file without options.
func isPublicKey(text string) bool {
	kind, rest, _ := strings.Cut(text, " ")
	encoded, _, _ := strings.Cut(rest, " ")
	// The key itself starts with the length and the text of its kind.
	key, err := base64.StdEncoding.DecodeString(encoded)
	return err == nil && kind != "" && !strings.ContainsAny(text, "\r\n") &&
		strings.HasPrefix(string(key), string(binary.BigEndian.AppendUint32(nil, uint32(len(kind))))+kind)
}
