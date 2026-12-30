package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	releasesURL = "https://github.com/kodykebab/firekeeper/releases/download"
	// maximumTextBytes is above the size of the checksums and their signature, and maximumPackageBytes above each package.
	maximumTextBytes    = 1 << 20
	maximumPackageBytes = 512 << 20
)

// releaseKey checks each release. The private key is not in this repository. See docs/releasing.md.
//
//go:embed release.pub
var releaseKey []byte

// release downloads the packages of one version.
type release struct {
	url     string
	version string
	// directory takes the packages.
	directory string
	// checksums has the SHA-256 of each file of the release.
	checksums map[string]string
}

// openRelease trusts the checksums only with a signature of the release key.
func openRelease(ctx context.Context, url, version, directory string, encodedKey []byte) (*release, error) {
	block, _ := pem.Decode(encodedKey)
	if block == nil {
		return nil, errors.New("this fk has no key for the check of a download. Use --packages DIRECTORY")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("the release key is not an Ed25519 key")
	}
	r := &release{url: url, version: version, directory: directory, checksums: map[string]string{}}
	var checksums, signature bytes.Buffer
	if err := r.download(ctx, "checksums.txt", &checksums, maximumTextBytes); err != nil {
		return nil, err
	}
	if err := r.download(ctx, "checksums.txt.sig", &signature, maximumTextBytes); err != nil {
		return nil, err
	}
	if !ed25519.Verify(key, checksums.Bytes(), signature.Bytes()) {
		return nil, fmt.Errorf("the signature of version %s is wrong. Do not install these packages", version)
	}
	for line := range strings.Lines(checksums.String()) {
		if checksum, name, found := strings.Cut(strings.TrimSpace(line), "  "); found {
			r.checksums[name] = checksum
		}
	}
	return r, nil
}

// fetch downloads a file once and returns its path. A file without the signed checksum gets no final name.
func (r *release) fetch(ctx context.Context, name string) (path string, err error) {
	// The name contains the version, so the signed checksums of an old release never fit.
	want := r.checksums[name]
	if want == "" {
		return "", fmt.Errorf("version %s has no package %s", r.version, name)
	}
	path = filepath.Join(r.directory, name)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	file, err := os.Create(path + ".part")
	if err != nil {
		return "", err
	}
	if !isTerminal {
		fmt.Println("downloading " + name)
	}
	hash := sha256.New()
	err = working(ctx, "downloading "+name, func(ctx context.Context, _ io.Writer) error {
		return r.download(ctx, name, io.MultiWriter(file, hash), maximumPackageBytes)
	})
	if err := cmp.Or(err, file.Close()); err != nil {
		return "", err
	}
	if hex.EncodeToString(hash.Sum(nil)) != want {
		return "", fmt.Errorf("the download of %s is damaged or was changed", name)
	}
	return path, os.Rename(file.Name(), path)
}

func (r *release) download(ctx context.Context, name string, to io.Writer, maximumBytes int64) error {
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url+"/v"+r.version+"/"+name, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", "firekeeper")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusNotFound:
		return fmt.Errorf("there is no release of version %s with %s. Use --packages DIRECTORY for packages that you built", r.version, name)
	case response.StatusCode != http.StatusOK:
		return fmt.Errorf("the download of %s failed: %s", name, response.Status)
	}
	copied, err := io.Copy(to, io.LimitReader(response.Body, maximumBytes+1))
	if err == nil && copied > maximumBytes {
		err = fmt.Errorf("%s is too large", name)
	}
	return err
}
