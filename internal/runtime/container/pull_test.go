package container

import (
	"errors"
	"testing"

	"github.com/kodykebab/firekeeper/internal/runtime"
)

// TestUnavailable has the words of Docker 29 and Podman 4.9.
func TestUnavailable(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"unexpected status from HEAD request to https://registry-1.docker.io/v2/library/busybox/manifests/1.37: 429 Too Many Requests": true,
		"toomanyrequests: You have reached your unauthenticated pull rate limit":                                                       true,
		"dial tcp: lookup registry.example on 127.0.0.53:53: no such host":                                                             true,
		"dial tcp 127.0.0.1:1: connect: connection refused":                                                                            true,
		"received unexpected HTTP status: 503 Service Unavailable":                                                                     true,
		"unexpected EOF":                              true,
		"manifest unknown: manifest unknown":          false,
		"quay.io/podman/hello:no-such-tag: not found": false,
		"error from registry: denied":                 false,
		"unexpected status from HEAD request to https://quay.io/v2/no-such-image/manifests/1: 401 Unauthorized": false,
		"Requesting bearer token: invalid status code from registry 403 (Forbidden)":                            false,
		"no matching manifest for linux/arm64/v8 in the manifest list entries":                                  false,
	} {
		if got := errors.Is(unavailable(errors.New(text)), runtime.ErrImageUnavailable); got != want {
			t.Errorf("%s: %t", text, got)
		}
	}
}

func TestPullErrors(t *testing.T) {
	t.Parallel()
	driver := newDriver(t)
	for image, want := range map[string]bool{
		"127.0.0.1:1/x/y:1":                      true,
		"registry.invalid/x/y:1":                 true,
		"quay.io/podman/hello:no-such-tag":       false,
		"ghcr.io/kodykebab/no-such-image:1":      false,
		"quay.io/no-such-org-fk/no-such-image:1": false,
	} {
		_, err := driver.Pull(t.Context(), image)
		if err == nil || errors.Is(err, runtime.ErrImageUnavailable) != want {
			t.Errorf("%s: %v", image, err)
		}
	}
}
