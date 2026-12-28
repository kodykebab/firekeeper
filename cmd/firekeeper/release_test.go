package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestRelease signs with the command of .goreleaser.yaml and checks what a server can do without the key.
func TestRelease(t *testing.T) {
	source := t.TempDir()
	openssl := func(arguments ...string) {
		t.Helper()
		if output, err := exec.Command("openssl", arguments...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	if output, err := exec.Command("openssl", "version").Output(); err != nil || !strings.HasPrefix(string(output), "OpenSSL 3") {
		t.Skip("this test needs OpenSSL 3")
	}
	private, public := filepath.Join(source, "key"), filepath.Join(source, "key.pub")
	openssl("genpkey", "-algorithm", "ed25519", "-out", private)
	openssl("pkey", "-in", private, "-pubout", "-out", public)
	key, err := os.ReadFile(public)
	if err != nil {
		t.Fatal(err)
	}

	const name = "firekeeper-agent_0.3.0_linux_arm64.deb"
	files := map[string]string{name: "the package"}
	files["checksums.txt"] = fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(files[name])), name)
	checksums, signature := filepath.Join(source, "checksums.txt"), filepath.Join(source, "signature")
	if err := os.WriteFile(checksums, []byte(files["checksums.txt"]), 0o600); err != nil {
		t.Fatal(err)
	}
	openssl("pkeyutl", "-sign", "-rawin", "-inkey", private, "-in", checksums, "-out", signature)
	signed, err := os.ReadFile(signature)
	if err != nil {
		t.Fatal(err)
	}
	files["checksums.txt.sig"] = string(signed)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		// A server that sends an old release for the new version is one of the attacks.
		_, file := filepath.Split(request.URL.Path)
		if content, found := files[file]; found && !strings.HasPrefix(request.URL.Path, "/v9.") {
			fmt.Fprint(writer, content)
			return
		}
		http.NotFound(writer, request)
	}))
	defer server.Close()
	open := func(version string, key []byte) (*release, error) {
		return openRelease(t.Context(), server.URL, version, t.TempDir(), key)
	}
	wantError := func(what string, err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", what, err)
		}
	}

	opened, err := open("0.3.0", key)
	if err != nil {
		t.Fatal(err)
	}
	files[name] = "another package"
	_, err = opened.fetch(t.Context(), name)
	wantError("a changed package", err, "was changed")
	if _, err := os.Stat(filepath.Join(opened.directory, name)); err == nil {
		t.Error("a changed package has its final name")
	}
	files[name] = "the package"
	path, err := opened.fetch(t.Context(), name)
	if content, _ := os.ReadFile(path); err != nil || string(content) != "the package" {
		t.Errorf("%q, %v", content, err)
	}

	old, err := open("0.4.0", key)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.fetch(t.Context(), "firekeeper-agent_0.4.0_linux_arm64.deb")
	wantError("an old release under a new version", err, "has no package")
	_, err = open("9.0.0", key)
	wantError("an unknown version", err, "there is no release")
	_, err = open("0.3.0", []byte("There is no release key yet."))
	wantError("a build without a key", err, "--packages")
	files["checksums.txt"] += "00  extra\n"
	_, err = open("0.3.0", key)
	wantError("changed checksums", err, "signature")
}
