package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type server struct {
	*testing.T
	store *Store
	url   string
}

func newServer(t *testing.T) server {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	listening := httptest.NewServer(store)
	t.Cleanup(listening.Close)
	return server{t, store, listening.URL}
}

func (s server) call(method, path, body string, want int) (*http.Response, string) {
	s.Helper()
	request, err := http.NewRequest(method, s.url+path, strings.NewReader(body))
	if err != nil {
		s.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		s.Fatal(err)
	}
	defer response.Body.Close()
	content, _ := io.ReadAll(response.Body)
	if response.StatusCode != want {
		s.Fatalf("%s %s: %d %s, want %d", method, path, response.StatusCode, content, want)
	}
	return response, string(content)
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s server) pushBlob(content string) string {
	s.Helper()
	started, _ := s.call("POST", "/v2/app/blobs/uploads/", "", 202)
	half := len(content) / 2
	s.call("PATCH", started.Header.Get("Location"), content[:half], 202)
	s.call("PUT", started.Header.Get("Location")+"?digest="+digestOf(content), content[half:], 201)
	return digestOf(content)
}

func (s server) pushImage(tag, layer string) (digest string) {
	s.Helper()
	content := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":%q},"layers":[{"digest":%q},{"digest":%q}]}`,
		s.pushBlob("config of "+layer), s.pushBlob("shared layer"), s.pushBlob(layer))
	s.call("PUT", "/v2/app/manifests/"+tag, content, 201)
	return digestOf(content)
}

func (s server) age(days int) {
	s.Helper()
	at := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	filepath.WalkDir(s.store.directory, func(path string, _ os.DirEntry, _ error) error { return os.Chtimes(path, at, at) })
}

func TestPushAndPull(t *testing.T) {
	s := newServer(t)
	s.call("GET", "/v2/", "", 200)
	digest := s.pushImage("v1", "first")
	response, content := s.call("GET", "/v2/app/manifests/v1", "", 200)
	if response.Header.Get("Docker-Content-Digest") != digest || digestOf(content) != digest {
		t.Errorf("the tag gives %s", response.Header.Get("Docker-Content-Digest"))
	}
	if got := response.Header.Get("Content-Type"); got != "application/vnd.oci.image.manifest.v1+json" {
		t.Errorf("content type %s", got)
	}
	s.call("GET", "/v2/app/manifests/"+digest, "", 200)
	if _, content := s.call("GET", "/v2/app/blobs/"+digestOf("first"), "", 200); content != "first" {
		t.Errorf("the layer is %q", content)
	}
	s.call("HEAD", "/v2/app/blobs/"+digestOf("absent"), "", 404)
}

func TestRefusals(t *testing.T) {
	s := newServer(t)
	started, _ := s.call("POST", "/v2/app/blobs/uploads/", "", 202)
	s.call("PUT", started.Header.Get("Location")+"?digest="+digestOf("other"), "content", 400)
	s.call("GET", "/v2/app/blobs/"+digestOf("other"), "", 404)
	s.call("PUT", "/v2/app/manifests/v1", `{"config":{"digest":"`+digestOf("absent")+`"}}`, 400)
	s.call("PUT", "/v2/app/manifests/v1", `{"config":{"digest":"sha256:../../x"}}`, 400)
	s.call("GET", "/v2/app/manifests/..%2F..%2Fsecret", "", 404)
	s.call("POST", "/v2/..%2Fapp/blobs/uploads/", "", 400)
	s.call("PATCH", "/v2/app/blobs/uploads/..%2Fblobs", "x", 400)
	if _, err := Open(filepath.Join(t.TempDir(), "not mounted")); err == nil {
		t.Error("the store created a missing directory")
	}
}

func TestCleanKeepsNeededImages(t *testing.T) {
	s := newServer(t)
	kept, dropped := s.pushImage("v1", "first"), s.pushImage("v2", "second")
	s.age(2)
	fresh := s.pushImage("v3", "third")
	if err := s.store.Clean([]string{kept, digestOf("never seen")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for path, status := range map[string]int{
		"manifests/" + kept: 200, "blobs/" + digestOf("first"): 200, "blobs/" + digestOf("shared layer"): 200, "manifests/v1": 200,
		"manifests/" + fresh: 200, "blobs/" + digestOf("third"): 200,
		"manifests/" + dropped: 404, "blobs/" + digestOf("second"): 404, "manifests/v2": 404,
	} {
		s.call("GET", "/v2/app/"+path, "", status)
	}
}

// TestCleanDuringPush covers a push that relies on a blob that no image needs any more.
func TestCleanDuringPush(t *testing.T) {
	s := newServer(t)
	s.pushImage("v1", "first")
	s.age(2)
	s.call("HEAD", "/v2/app/blobs/"+digestOf("first"), "", 200)
	if err := s.store.Clean(nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.call("HEAD", "/v2/app/blobs/"+digestOf("first"), "", 200)
}
