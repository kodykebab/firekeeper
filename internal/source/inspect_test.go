package source

import (
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"
)

func TestInspect(t *testing.T) {
	postgres, redis := func(file string) Need { return Need{PostgreSQL, file} }, func(file string) Need { return Need{Redis, file} }
	for name, test := range map[string]struct {
		files map[string]string
		want  Findings
	}{
		"the port of the last stage": {
			map[string]string{"Dockerfile": "FROM node AS build\nEXPOSE 9229\nFROM nginx\nexpose 8080/tcp 8443\n"},
			Findings{Dockerfile: true, Port: 8080, MemoryMiB: 512},
		},
		"no port from a variable or for UDP": {
			map[string]string{"Dockerfile": "FROM x\nEXPOSE $PORT\nEXPOSE 53/udp\n"},
			Findings{Dockerfile: true, MemoryMiB: 512},
		},
		"a Dockerfile wins over a language": {
			map[string]string{"Dockerfile": "FROM x", "package.json": `{"dependencies": {"pg": "8", "ioredis": "5"}}`, "docker-compose.yml": ""},
			Findings{Dockerfile: true, MemoryMiB: 512, Needs: []Need{postgres("package.json"), redis("package.json")}, ComposeFile: "docker-compose.yml"},
		},
		"a server with pages": {
			map[string]string{"Gemfile": "gem 'rails'\ngem \"pg\", \"~> 1.5\"\ngem 'sidekiq'\n", "package.json": `{}`},
			Findings{Language: "Ruby", Port: 8080, MemoryMiB: 512, Needs: []Need{postgres("Gemfile"), redis("Gemfile")}},
		},
		"Python": {
			map[string]string{"pyproject.toml": "dependencies = [\n  \"psycopg[binary]>=3\",\n]\n", "requirements.txt": "redis==5\n"},
			Findings{Language: "Python", Port: 8080, MemoryMiB: 512, Needs: []Need{redis("requirements.txt"), postgres("pyproject.toml")}},
		},
		"Go": {
			map[string]string{"go.mod": "require github.com/jackc/pgx/v5 v5.7.0\n"},
			Findings{Language: "Go", Port: 8080, MemoryMiB: 512, Needs: []Need{postgres("go.mod")}},
		},
		"Java needs more memory": {
			map[string]string{"pom.xml": "<groupId>org.postgresql</groupId>"},
			Findings{Language: "Java", Port: 8080, MemoryMiB: 1024, Needs: []Need{postgres("pom.xml")}},
		},
		"functions": {
			map[string]string{"hello.js": "", "hello.test.js": "", "package.json": `{"dependencies": {"pg": "8"}}`},
			Findings{Functions: true, Port: 8080, MemoryMiB: 128, Needs: []Need{postgres("package.json")}},
		},
		"functions without packages": {map[string]string{"hello.ts": ""}, Findings{Functions: true, Port: 8080, MemoryMiB: 128}},
		"a package that starts":      {map[string]string{"hello.js": "", "package.json": `{"scripts": {"start": "node hello.js"}}`}, Findings{Language: "Node.js", Port: 8080, MemoryMiB: 512}},
		"only shared code":           {map[string]string{"_lib.js": "", "types.d.ts": "", "vite.config.ts": ""}, Findings{MemoryMiB: 512}},
		".NET":                       {map[string]string{"Shop.csproj": ""}, Findings{Language: ".NET", Port: 8080, MemoryMiB: 512}},
		"other names":                {map[string]string{"package.json": `{"name": "pg-notes", "dependencies": {"redis-info": "1"}}`}, Findings{Language: "Node.js", Port: 8080, MemoryMiB: 512}},
		"nothing to build":           {map[string]string{"README.md": "postgres"}, Findings{MemoryMiB: 512}},
		"another Dockerfile":         {map[string]string{"Dockerfile.dev": "EXPOSE 1"}, Findings{MemoryMiB: 512}},
		"the first file wins":        {map[string]string{"compose.yaml": "", "docker-compose.yml": ""}, Findings{MemoryMiB: 512, ComposeFile: "compose.yaml"}},
	} {
		found, err := Inspect(slices.Collect(maps.Keys(test.files)), func(name string) ([]byte, error) { return []byte(test.files[name]), nil })
		if err != nil || !reflect.DeepEqual(found, test.want) {
			t.Errorf("%s: %+v, %v, want %+v", name, found, err, test.want)
		}
	}
	broken := errors.New("broken")
	if _, err := Inspect([]string{"go.mod"}, func(string) ([]byte, error) { return nil, broken }); !errors.Is(err, broken) {
		t.Errorf("a file that nobody can read gave %v", err)
	}
}
