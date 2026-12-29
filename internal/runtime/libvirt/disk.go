package libvirt

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/digitalocean/go-libvirt"
	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/libvirtsocket"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

const (
	// poolName is the storage pool for the disks of new VMs. An admin can define it at another place first.
	poolName      = "firekeeper"
	poolDirectory = "/var/lib/libvirt/images/firekeeper"
	// imageHeaderBytes holds all fields that the check of an image reads.
	imageHeaderBytes = 104
)

// HasDisk implements runtime.VMs.
func (d *Driver) HasDisk(ctx context.Context, name string) (bool, error) {
	client, disconnect, err := libvirtsocket.Connect(ctx, d.socket)
	if err != nil {
		return false, err
	}
	defer disconnect()
	pool, err := openPool(client)
	if err != nil {
		return false, err
	}
	_, err = client.StorageVolLookupByName(pool, name)
	if isMissing(err) {
		return false, nil
	}
	return err == nil, err
}

// DeleteDisk implements runtime.VMs.
func (d *Driver) DeleteDisk(ctx context.Context, name string) error {
	client, disconnect, err := libvirtsocket.Connect(ctx, d.socket)
	if err != nil {
		return err
	}
	defer disconnect()
	pool, err := openPool(client)
	if err != nil {
		return err
	}
	return deleteVolume(client, pool, name)
}

// CreateBase implements runtime.VMs.
func (d *Driver) CreateBase(ctx context.Context, request runtime.BaseRequest) (digest string, err error) {
	if goruntime.GOARCH != "amd64" {
		return "", fmt.Errorf("%w: Firekeeper creates VMs only on x86-64", runtime.ErrRefused)
	}
	response, err := download(ctx, request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	client, disconnect, err := libvirtsocket.Connect(ctx, d.socket)
	if err != nil {
		return "", err
	}
	defer disconnect()
	pool, err := openPool(client)
	if err != nil {
		return "", err
	}
	if _, _, _, available, err := client.StoragePoolGetInfo(pool); err != nil {
		return "", err
	} else if available < uint64(response.ContentLength) {
		return "", fmt.Errorf("the image has %d MiB, but only %d MiB are free for disks of VMs", response.ContentLength>>20, available>>20)
	}
	image := bufio.NewReader(response.Body)
	header, err := image.Peek(imageHeaderBytes)
	if err != nil {
		return "", fmt.Errorf("%w: %w", runtime.ErrImageUnavailable, err)
	}
	if problem := imageProblem(header); problem != "" {
		return "", errors.New(problem)
	}
	volume, err := client.StorageVolCreateXML(pool, volumeXML(request.Name, "qcow2", response.ContentLength, "<permissions><mode>0644</mode></permissions>", ""), 0)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	if err := client.StorageVolUpload(volume, io.TeeReader(image, hash), 0, uint64(response.ContentLength), 0); err != nil {
		return "", fmt.Errorf("%w: %w", runtime.ErrImageUnavailable, err)
	}
	digest = hex.EncodeToString(hash.Sum(nil))
	if request.SHA256 != "" && request.SHA256 != digest {
		return "", fmt.Errorf("the image has the checksum %s, and the manifest wants another one", digest)
	}
	// libvirt reads the size of the image only now.
	return digest, client.StoragePoolRefresh(pool, 0)
}

// UsedBases implements runtime.VMs.
func (d *Driver) UsedBases(ctx context.Context) (names []string, err error) {
	client, disconnect, err := libvirtsocket.Connect(ctx, d.socket)
	if err != nil {
		return nil, err
	}
	defer disconnect()
	pool, err := openPool(client)
	if err != nil {
		return nil, err
	}
	// An admin can add or delete files without libvirt.
	if err := client.StoragePoolRefresh(pool, 0); err != nil {
		return nil, err
	}
	volumes, _, err := client.StoragePoolListAllVolumes(pool, 1, 0)
	if err != nil {
		return nil, err
	}
	for _, volume := range volumes {
		text, err := client.StorageVolGetXMLDesc(volume, 0)
		if err != nil {
			return nil, err
		}
		var saved struct {
			Base string `xml:"backingStore>path"`
		}
		if err := xml.Unmarshal([]byte(text), &saved); err != nil {
			return nil, fmt.Errorf("read the definition of the disk %s: %w", volume.Name, err)
		}
		if saved.Base != "" {
			names = append(names, filepath.Base(saved.Base))
		}
	}
	return names, nil
}

// CreateDisk implements runtime.VMs.
func (d *Driver) CreateDisk(ctx context.Context, request runtime.DiskRequest) error {
	client, disconnect, err := libvirtsocket.Connect(ctx, d.socket)
	if err != nil {
		return err
	}
	defer disconnect()
	pool, err := openPool(client)
	if err != nil {
		return err
	}
	base, path, err := findBase(client, pool, request.Base)
	if err != nil {
		return err
	}
	if _, capacity, _, err := client.StorageVolGetInfo(base); err != nil {
		return err
	} else if uint64(request.Bytes) < capacity {
		return fmt.Errorf("%w: the image needs a disk of %d MiB or more", runtime.ErrRefused, capacity>>20)
	}
	var escaped strings.Builder
	if err := xml.EscapeText(&escaped, []byte(path)); err != nil {
		return err
	}
	_, err = client.StorageVolCreateXML(pool, volumeXML(request.Name, "qcow2", request.Bytes, "", "<backingStore><path>"+escaped.String()+"</path><format type='qcow2'/></backingStore>"), 0)
	return err
}

func findBase(client *libvirt.Libvirt, pool libvirt.StoragePool, name string) (base libvirt.StorageVol, path string, err error) {
	base, err = client.StorageVolLookupByName(pool, name)
	if isMissing(err) {
		return base, "", fmt.Errorf("%w: the image %s is gone from the storage pool %s, and the disk of this VM needs it", runtime.ErrRefused, name, poolName)
	}
	if err == nil {
		path, err = client.StorageVolGetPath(base)
	}
	return base, path, err
}

// grow gives the disk its size. It never makes a disk smaller, because that destroys data.
func grow(client *libvirt.Libvirt, volume libvirt.StorageVol, wanted int64) error {
	_, capacity, _, err := client.StorageVolGetInfo(volume)
	switch {
	case err != nil:
		return err
	case uint64(wanted) < capacity:
		return fmt.Errorf("%w: the disk has %d MiB already, and it cannot become smaller", runtime.ErrRefused, capacity>>20)
	case uint64(wanted) == capacity:
		return nil
	}
	return client.StorageVolResize(volume, uint64(wanted), 0)
}

func download(ctx context.Context, request runtime.BaseRequest) (*http.Response, error) {
	client := &http.Client{CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if next.URL.Scheme != "https" && request.SHA256 == "" {
			return fmt.Errorf("%w: the server redirects to a connection without TLS. Set the checksum `sha256`", runtime.ErrRefused)
		}
		if len(via) >= 10 {
			return fmt.Errorf("%w: too many redirects", runtime.ErrRefused)
		}
		return nil
	}}
	question, err := http.NewRequestWithContext(ctx, http.MethodGet, request.Image, nil)
	if err != nil {
		return nil, err
	}
	question.Header.Set("User-Agent", "firekeeper")
	response, err := client.Do(question)
	if errors.Is(err, runtime.ErrRefused) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", runtime.ErrImageUnavailable, err)
	}
	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= http.StatusInternalServerError {
		response.Body.Close()
		return nil, fmt.Errorf("%w: the server answered %s", runtime.ErrImageUnavailable, response.Status)
	}
	if response.StatusCode != http.StatusOK || response.ContentLength < imageHeaderBytes {
		response.Body.Close()
		return nil, fmt.Errorf("the download of the image: the server answered %s with %d bytes", response.Status, response.ContentLength)
	}
	return response, nil
}

// imageProblem returns why the image must not become a disk. An image can name files of the host, which the VM could then read.
func imageProblem(header []byte) string {
	const externalData = 1 << 2
	switch {
	case !bytes.HasPrefix(header, []byte("QFI\xfb")):
		return "the image is not in the format qcow2"
	case binary.BigEndian.Uint64(header[8:]) != 0:
		return "the image needs another file as its base"
	case binary.BigEndian.Uint32(header[4:]) >= 3 && binary.BigEndian.Uint64(header[72:])&externalData != 0:
		return "the image keeps its data in another file"
	}
	return ""
}

func openPool(client *libvirt.Libvirt) (libvirt.StoragePool, error) {
	pool, err := client.StoragePoolLookupByName(poolName)
	if isMissing(err) {
		text := "<pool type='dir'><name>" + poolName + "</name><uuid>" + uuid.NewString() + "</uuid><target><path>" + poolDirectory + "</path></target></pool>"
		// libvirt saves the pool only after its directory exists. A saved pool without one would never start.
		pool, err = client.StoragePoolCreateXML(text, libvirt.StoragePoolCreateWithBuild)
		if err == nil {
			_, err = client.StoragePoolDefineXML(text, 0)
		}
		if err == nil {
			err = client.StoragePoolSetAutostart(pool, 1)
		}
	}
	if err != nil {
		return pool, err
	}
	active, err := client.StoragePoolIsActive(pool)
	if err != nil || active != 0 {
		return pool, err
	}
	return pool, client.StoragePoolCreate(pool, 0)
}

func deleteVolume(client *libvirt.Libvirt, pool libvirt.StoragePool, name string) error {
	volume, err := client.StorageVolLookupByName(pool, name)
	if isMissing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return client.StorageVolDelete(volume, 0)
}

func volumeXML(name, format string, bytes int64, permissions, base string) string {
	return fmt.Sprintf("<volume><name>%s</name><capacity>%d</capacity><allocation>0</allocation><target><format type='%s'/>%s</target>%s</volume>", name, bytes, format, permissions, base)
}
