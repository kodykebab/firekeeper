package container

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/kodykebab/firekeeper/internal/runtime"
)

const (
	labelHelper = "io.firekeeper.helper"
	helperImage = "localhost/firekeeper-helper:1"
	// removeTimeout covers the end of a helper that waits for a slow disk.
	removeTimeout = time.Minute
	helperPoll    = 100 * time.Millisecond
)

// certificateFiles are the places where distributions keep the certificates that they trust.
var certificateFiles = []string{"/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt", "/etc/ssl/ca-bundle.pem", "/etc/ssl/cert.pem"}

// RunHelper implements runtime.Containers.
func (d *Driver) RunHelper(ctx context.Context, request runtime.HelperRequest) (err error) {
	name := d.helperName(request.Name)
	if err := d.ensureHelperImage(ctx); err != nil {
		return fmt.Errorf("prepare the image of the helper: %w", err)
	}
	options, err := d.helperOptions(name, request)
	if err != nil {
		return err
	}
	created, err := d.createHelper(ctx, name, options)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.removeHelper(context.WithoutCancel(ctx), name)) }()
	var output runtime.LastText
	err = d.runAttached(ctx, created.ID, &output)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if text := strings.TrimSpace(output.String()); text != "" {
		return errors.New(text)
	}
	return err
}

// runAttached starts a container and copies its output until the container ends.
func (d *Driver) runAttached(ctx context.Context, id string, output io.Writer) error {
	attached, err := d.client.ContainerAttach(ctx, id, client.ContainerAttachOptions{Stream: true, Stdout: true, Stderr: true})
	if err != nil {
		return err
	}
	defer attached.Close()
	defer context.AfterFunc(ctx, attached.Close)()
	if _, err := d.client.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return err
	}
	if _, err = stdcopy.StdCopy(output, output, attached.Reader); ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (d *Driver) helperName(name string) string { return "fk-" + name + "-" + d.authority }

// RemoveHelpers implements runtime.Containers.
func (d *Driver) RemoveHelpers(ctx context.Context) error {
	return errors.Join(d.removeHelper(ctx, d.helperName(runtime.HelperWorker)), d.removeHelper(ctx, d.helperName(runtime.HelperReader)))
}

// createHelper ends the previous helper first. An agent that just died can have asked for one that appears only now. A copy
// counts as a helper.
func (d *Driver) createHelper(ctx context.Context, name string, options client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	deadline := time.Now().Add(removeTimeout)
	for {
		if err := d.removeHelper(ctx, name); err != nil {
			return client.ContainerCreateResult{}, fmt.Errorf("end the previous helper: %w", err)
		}
		created, err := d.client.ContainerCreate(ctx, options)
		// Podman does not always mark this error as a conflict.
		taken := err != nil && (errdefs.IsConflict(err) || strings.Contains(err.Error(), "already in use"))
		if !taken || time.Now().After(deadline) {
			return created, err
		}
		select {
		case <-ctx.Done():
			return created, ctx.Err()
		case <-time.After(helperPoll):
		}
	}
}

func (d *Driver) helperOptions(name string, request runtime.HelperRequest) (client.ContainerCreateOptions, error) {
	program, err := os.Executable()
	if err != nil {
		return client.ContainerCreateOptions{}, err
	}
	mounts := []mount.Mount{{Type: mount.TypeBind, Source: program, Target: "/firekeeper-agent", ReadOnly: true}}
	if certificates := trustedCertificates(); certificates != "" {
		mounts = append(mounts, mount.Mount{Type: mount.TypeBind, Source: certificates, Target: certificateFiles[0], ReadOnly: true})
	}
	for _, directory := range request.Directories {
		if directory.Volume != "" {
			mounts = append(mounts, runtimeVolume(directory.Volume, directory.Path, directory.ReadOnly))
			continue
		}
		// Podman creates a missing directory, maybe on the wrong filesystem.
		if _, err := os.Stat(directory.Source); err != nil {
			return client.ContainerCreateOptions{}, err
		}
		mounts = append(mounts, mount.Mount{Type: mount.TypeBind, Source: directory.Source, Target: directory.Path, ReadOnly: directory.ReadOnly})
	}
	return client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image: helperImage, Entrypoint: []string{"/firekeeper-agent", request.Command}, User: "0", AttachStdout: true, AttachStderr: true,
			Labels: map[string]string{labelHelper: d.authority},
		},
		HostConfig: &container.HostConfig{
			Mounts: mounts, NetworkMode: "bridge", ReadonlyRootfs: true, Tmpfs: map[string]string{"/tmp": ""},
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
			// SELinux would otherwise ask for a new label on each file of the volumes.
			SecurityOpt: []string{"label=disable", "no-new-privileges"},
			// A restore sets the owner and the mode of files that belong to any user.
			CapDrop: []string{"ALL"}, CapAdd: []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID"},
			LogConfig: container.LogConfig{Type: "none"},
			Resources: container.Resources{Memory: request.MemoryBytes, MemorySwap: request.MemoryBytes},
		},
	}, nil
}

// trustedCertificates returns the file with the certificates of this host, without links that the helper cannot follow.
func trustedCertificates() string {
	for _, file := range certificateFiles {
		if path, err := filepath.EvalSymlinks(file); err == nil {
			return path
		}
	}
	return ""
}

// ensureHelperImage makes an empty image. A cleanup of the host can remove it at any time.
func (d *Driver) ensureHelperImage(ctx context.Context) error {
	if _, err := d.client.ImageInspect(ctx, helperImage); err == nil || !errdefs.IsNotFound(err) {
		return err
	}
	// Two empty blocks are a tar archive without a file.
	empty := client.ImageImportSource{Source: bytes.NewReader(make([]byte, 1024)), SourceName: "-"}
	response, err := d.client.ImageImport(ctx, empty, helperImage, client.ImageImportOptions{})
	if err != nil {
		return err
	}
	defer response.Close()
	return copyMessages(io.Discard, response)
}

// removeHelper also ends a helper that still runs. This is safe at each step of its work.
func (d *Driver) removeHelper(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, removeTimeout)
	defer cancel()
	for {
		_, err := d.client.ContainerRemove(ctx, name, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		if errdefs.IsNotFound(err) {
			return nil
		}
		// Another removal can already run. Its container is gone only when nobody finds it.
		if err != nil && !errdefs.IsConflict(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(helperPoll):
		}
	}
}
