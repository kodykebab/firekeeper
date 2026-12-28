package catalog

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/model"
)

const digest = "@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

const wiki = `title: Wiki
description: Keeps notes.
homepage: https://example.com
version: "1.2.0"
page: { workload: wiki, port: 80 }
stack:
  volumes: { wiki-data: {} }
  workloads:
    wiki:
      container:
        image: example.com/wiki:1.2.0` + digest + `
        memory: 64Mi
        env: { KEY: { secret: key } }
        mounts:
          - { volume: wiki-data, path: /data }
          - { secret: file, path: /run/file }
      health: { tcp: 80 }
`

func archive(t *testing.T, files ...string) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	zipped := gzip.NewWriter(&buffer)
	unzipped := tar.NewWriter(zipped)
	for index := 0; index < len(files); index += 2 {
		if err := unzipped.WriteHeader(&tar.Header{Name: files[index], Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(files[index+1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := unzipped.Write([]byte(files[index+1])); err != nil {
			t.Fatal(err)
		}
	}
	unzipped.Close()
	zipped.Close()
	return &buffer
}

func TestUnpack(t *testing.T) {
	definitions, err := Unpack(archive(t, "README.md", "text", "catalog-main/apps/wiki.yaml", wiki, "catalog-main/apps/more/x.yaml", "", "catalog-main/apps/logo.png", ""))
	if err != nil || len(definitions) != 1 || definitions["wiki"] != wiki {
		t.Fatalf("%v, %v", definitions, err)
	}
	big := strings.Repeat("x", maximumDefinitionBytes+1)
	for want, content := range map[string]*bytes.Buffer{
		"not a .tar.gz":     bytes.NewBufferString("text"),
		"has no file":       archive(t, "README.md", "text"),
		"more than 64 KiB":  archive(t, "apps/wiki.yaml", big),
		"two apps":          archive(t, "apps/wiki.yaml", wiki, "x/apps/wiki.yaml", wiki),
		"more than 64 MiB":  archive(t, "zeros", strings.Repeat("\x00", maximumUnpackedBytes+1), "apps/wiki.yaml", wiki),
		"read the archive:": bytes.NewBuffer(archive(t, "apps/wiki.yaml", wiki).Bytes()[:200]),
	} {
		if _, err := Unpack(content); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestCommunityRules(t *testing.T) {
	apps, err := Community("mine", Definitions{"wiki": wiki})
	if err != nil {
		t.Fatal(err)
	}
	if apps[0].ID() != "mine/wiki" {
		t.Errorf("the ID is %s", apps[0].ID())
	}
	stack, err := apps[0].Draft("notes", "arch", "")
	if err != nil || strings.Join(stack.Workloads[0].Intent.SecretNames(), " ") != "notes-file notes-key" {
		t.Errorf("the app reads %v, %v", stack.Workloads[0].Intent.SecretNames(), err)
	}
	tests := []struct{ old, new, want string }{
		{digest, "", "a digest"},
		{"memory: 64Mi\n", "memory: 64Mi\n        lan: true\n", "lan"},
		{"memory: 64Mi\n", "memory: 64Mi\n        ports: [{ container: 80, host: 8080 }]\n", "ports"},
		{"      health: { tcp: 80 }\n", "", "health check"},
		{"      health: { tcp: 80 }\n", "      health: { tcp: 80 }\n      route: { host: a.local, port: 80 }\n", "page instead of a route"},
		{"wiki-data: {}", "wiki-data: { directory: /etc, filesystem: 0123-4567 }", "names a directory"},
		{"wiki-data", "data", "must start with wiki-"},
		{"    wiki:\n", "    web:\n", "the name must be wiki"},
		{"stack:\n", "stack:\n  name: other\n", "not name"},
		{"stack:\n", "script: rm\nstack:\n", "script"},
		{"https://example.com", "javascript:alert(1)", "https://"},
		{"title: Wiki", `title: "Wiki\e[2J"`, "one line"},
		{"port: 80 }\nstack", "port: 0 }\nstack", "port"},
		{"secret: file", "secret: " + strings.Repeat("f", 40), "secret"},
	}
	for _, test := range tests {
		if strings.Count(wiki, test.old) == 0 {
			t.Fatalf("the app has no %q", test.old)
		}
		if _, err := Community("mine", Definitions{"wiki": strings.ReplaceAll(wiki, test.old, test.new)}); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: %v, want %q", test.new, err, test.want)
		}
	}
}

func TestCommunityCannotUpdateAnOfficialApp(t *testing.T) {
	official, _ := Apps()
	fake := strings.ReplaceAll(wiki, "example.com/wiki:1.2.0", "docker.io/vaultwarden/server:99.0.0")
	community, err := Community("mine", Definitions{"vaultwarden": strings.ReplaceAll(fake, "wiki", "vaultwarden"), "wiki": wiki})
	if err != nil {
		t.Fatal(err)
	}
	updates := Updates(append(official, community...), []model.Intent{
		intentWith("vaultwarden", "docker.io/vaultwarden/server:1.0.0"), intentWith("wiki", "example.com/wiki:1.0.0"),
	})
	if len(updates) != 2 || updates[0].App.ID() != "mine/wiki" || updates[1].App.ID() != "vaultwarden" {
		t.Errorf("the updates are %v", updates)
	}
}
