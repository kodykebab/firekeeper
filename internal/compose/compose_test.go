package compose

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

const shop = `
name: My Shop
x-logging: &logging { driver: json-file }
services:
  db_main:
    image: postgres:${POSTGRES_VERSION:-17}
    restart: always
    environment: { POSTGRES_PASSWORD: "${DB_PASSWORD}", POSTGRES_DB: shop }
    volumes: [ "pgdata:/var/lib/postgresql/data", "./init.sql:/docker-entrypoint-initdb.d/init.sql:ro" ]
    healthcheck: { test: [ "CMD-SHELL", "pg_isready -U postgres" ], interval: 5s }
    mem_limit: 1.5g
  web:
    build: { context: ./web, dockerfile: Dockerfile.prod }
    restart: unless-stopped
    env_file: web.env
    environment:
      - DATABASE_URL=postgres://postgres:${DB_PASSWORD}@db_main/shop
      - PRICE=$$5
      - EMPTY=
      - FROM_SHELL
    ports: [ "8080:3000", "127.0.0.1:9229:9229", "5000-5001:5000-5001/udp" ]
    depends_on: { db_main: { condition: service_healthy }, cache: { condition: service_started } }
    labels: [ "traefik.enable=true" ]
    logging: *logging
    healthcheck: { test: "curl -f http://localhost:3000/health || exit 1", retries: 5 }
    volumes: [ "./uploads:/app/uploads", "/var/run/docker.sock:/var/run/docker.sock", { type: tmpfs, target: /tmp } ]
  cache:
    image: redis
    command: redis-server --save "" --requirepass '${CACHE_PASSWORD:?needed}'
    deploy: { resources: { limits: { cpus: "0.5", memory: 64M } }, replicas: 1 }
    ports: [ { target: 6379, published: "6379", host_ip: 127.0.0.1 } ]
volumes: { pgdata: { driver: local } }
networks: { default: {} }
`

func convert(t *testing.T, text string, options Options) Draft {
	t.Helper()
	options.Node = "arch"
	draft, err := Convert([]byte(text), options)
	if err != nil {
		t.Fatal(err)
	}
	return draft
}

func TestConvert(t *testing.T) {
	draft := convert(t, shop, Options{Variables: map[string]string{"DB_PASSWORD": "pw"}, ReadFile: func(path string) ([]byte, error) {
		if path != "web.env" {
			return nil, os.ErrNotExist
		}
		return []byte("# settings\nexport MODE='live'\nAPI_TOKEN=t0k\n"), nil
	}})
	want, err := os.ReadFile("testdata/shop.yaml")
	if err != nil || draft.Manifest != string(want) {
		t.Errorf("the manifest differs from testdata/shop.yaml (%v):\n%s", err, draft.Manifest)
	}
	secrets := map[string]string{
		"my-shop-db-main-postgres-password": "pw", "my-shop-web-api-token": "t0k", "my-shop-web-database-url": "postgres://postgres:pw@db_main/shop",
	}
	if !maps.Equal(draft.Secrets, secrets) {
		t.Errorf("the secrets are %v", draft.Secrets)
	}
	notes := strings.Join(draft.Notes, "\n")
	for _, note := range []string{
		"db_main is now db-main", "fk deploy my-shop/web ./web", "FROM_SHELL", "CACHE_PASSWORD", "/var/run/docker.sock", "temporary directory /tmp",
		"web: left out labels, logging", "the file: left out networks", "db-main: left out the health check", "web: waits only for the start of db-main, which has no health check",
		"fk secret set my-shop-db-main-init-sql < ./init.sql", "the volume web-uploads takes the place of the directory ./uploads", "the volume pgdata starts empty",
		"cache: Firekeeper starts it again", "cache: deploy: left out replicas", "the volume pgdata: left out driver",
	} {
		if !strings.Contains(notes, note) {
			t.Errorf("no note says %q", note)
		}
	}
	if strings.Contains(notes+draft.Manifest, "pw") || strings.Contains(notes+draft.Manifest, "t0k") {
		t.Error("a secret value is outside the secrets")
	}
}

func TestConvertRefuses(t *testing.T) {
	for name, text := range map[string]string{
		"no services":        "name: a",
		"no name":            "services: { web: { image: nginx } }",
		"no image":           "name: a\nservices: { web: { ports: [ 80:80 ] } }",
		"a bad port":         "name: a\nservices: { web: { image: nginx, ports: [ 80:many ] } }",
		"an unknown service": "name: a\nservices: { web: { image: nginx, depends_on: [ db ] } }",
		"two equal names":    "name: a\nservices: { a_b: { image: nginx }, a-b: { image: nginx } }",
		"an open quote":      "name: a\nservices: { web: { image: nginx, command: \"echo 'a\" } }",
	} {
		if draft, err := Convert([]byte(text), Options{Node: "arch"}); err == nil {
			t.Errorf("%s: %s", name, draft.Manifest)
		}
	}
}

func TestSecretInCommand(t *testing.T) {
	text := "name: a\nservices: { db: { image: redis, command: --requirepass $DB_PASSWORD } }"
	draft := convert(t, text, Options{Variables: map[string]string{"DB_PASSWORD": "hunter2"}})
	if notes := strings.Join(draft.Notes, "\n"); !strings.Contains(notes, "contains the value of DB_PASSWORD as plain text") || strings.Contains(notes, "hunter2") {
		t.Errorf("the notes are %q", notes)
	}
}

// TestEqualNames has names that become equal, because they are cut or lose their directory.
func TestEqualNames(t *testing.T) {
	long := strings.Repeat("a", 30)
	draft := convert(t, "name: "+long+"\nservices:\n  "+strings.Repeat("b", 30)+`:
    image: nginx
    environment: { FIRST_PASSWORD: one, SECOND_PASSWORD: two }
    volumes: [ "./a/app.conf:/a/app.conf", "./b/app.conf:/b/app.conf", "./a/data:/a/data", "./b/data:/b/data", "/cache/one", "/other/one" ]
`, Options{})
	stack := parse(t, draft)
	container := stack.Workloads[0].Intent.Container
	values, files, volumes := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for name, want := range map[string]string{"FIRST_PASSWORD": "one", "SECOND_PASSWORD": "two"} {
		secret := container.Environment[name].Secret
		if values[secret] = true; draft.Secrets[secret] != want {
			t.Errorf("%s has the value %q", name, draft.Secrets[secret])
		}
	}
	for _, mount := range container.Mounts {
		if mount.Secret != "" {
			files[mount.Secret] = true
		} else {
			volumes[mount.Volume] = true
		}
		if values[mount.Secret] {
			t.Errorf("the file and a variable share the secret %s", mount.Secret)
		}
	}
	if len(files) != 2 || len(volumes) != 4 || len(stack.Volumes) != 4 {
		t.Errorf("the files are %v and the volumes are %v", files, volumes)
	}
}

func TestSharedDirectory(t *testing.T) {
	draft := convert(t, `
name: a
services:
  api: { image: nginx, volumes: [ "./media:/srv/media", "./app.conf:/app.conf" ] }
  web: { image: nginx, volumes: [ { type: bind, source: media/, target: /usr/share/nginx/html, read_only: true }, "./app.conf:/web.conf" ] }
  own: { image: nginx, volumes: [ "media:/srv/media" ] }
`, Options{})
	mounts := map[string][]model.Mount{}
	for _, workload := range parse(t, draft).Workloads {
		mounts[workload.Intent.Name] = workload.Intent.Container.Mounts
	}
	if api, web := mounts["api"], mounts["web"]; api[0].Volume != web[0].Volume || !web[0].ReadOnly || api[1].Secret != web[1].Secret {
		t.Errorf("api has %v and web has %v", api, web)
	}
	if mounts["own"][0].Volume != "media" || mounts["api"][0].Volume == "media" {
		t.Errorf("a volume and a directory with the same name share their data: %v", mounts)
	}
}

func TestNotes(t *testing.T) {
	draft := convert(t, `
name: a
services:
  web:
    build: { context: ., target: prod, args: { VERSION: 1 } }
    restart: on-failure:3
    env_file: [ { path: gone.env, required: false } ]
    depends_on: { gone: { condition: service_started, required: false }, db: { condition: service_started, restart: true } }
    healthcheck: { test: curl http://localhost/, start_period: 1m }
    deploy: { resources: { limits: { memory: 1g, pids: 5 }, reservations: { devices: [ { capabilities: [ gpu ] } ] } } }
    volumes: [ { type: volume, source: data, target: /data, volume: { subpath: web } }, { type: image, source: nginx, target: /image } ]
  db: { image: redis, healthcheck: { test: "curl http://localhost:$$PORT/health" } }
`, Options{ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist }})
	notes := strings.Join(draft.Notes, "\n")
	for _, note := range []string{
		"web: build: left out args, target", "web: Firekeeper starts it again also when", "web: depends_on db: left out restart", "web: healthcheck: left out start_period",
		"web: deploy.resources: left out reservations", "web: deploy.resources.limits: left out pids", "web: the volume data: left out volume", "a mount of the type image",
		"db: left out the health check",
	} {
		if !strings.Contains(notes, note) {
			t.Errorf("no note says %q", note)
		}
	}
	if t.Failed() {
		t.Log(notes)
	}
}

func parse(t *testing.T, draft Draft) manifest.Stack {
	t.Helper()
	stacks, err := manifest.Parse(strings.NewReader(draft.Manifest))
	if err != nil {
		t.Fatal(err)
	}
	return stacks[0]
}

func TestVariables(t *testing.T) {
	v := variables{values: map[string]string{"SET": "a", "NONE": ""}, used: map[string]bool{}, missing: map[string]bool{}}
	for text, want := range map[string]string{
		"$SET-${SET}": "a-a", "$$SET": "$SET", "${NONE:-b}": "b", "${NONE-b}": "", "${OTHER-b}": "b", "${OTHER:-${SET}c}": "ac", "${OTHER:-${NONE:-${SET}}}d": "ad", "${SET:+d}": "d", "${NONE:+d}": "", "cost 5$": "cost 5$",
	} {
		if got := v.expand(text); got != want {
			t.Errorf("%s is %q, want %q", text, got, want)
		}
	}
	if v.expand("${GONE}"); !slices.Equal(slices.Collect(maps.Keys(v.missing)), []string{"GONE"}) {
		t.Errorf("the missing variables are %v", v.missing)
	}
}

func TestDotEnv(t *testing.T) {
	v := variables{values: map[string]string{"HOST": "db", "FROM_SHELL": "s"}, used: map[string]bool{}, missing: map[string]bool{}}
	values, err := v.parse(`# comment
export USER = 'ad\'min$X'
PASSWORD=p#w # comment
URL=postgres://${USER}:$PASSWORD@${HOST}/shop
HOST=other
KEY="-----BEGIN-----
a=\"b\"\n\$c $$d ${HOST}
-----END-----" # comment
yaml: value
FROM_SHELL
NOWHERE
EMPTY=
`)
	want := map[string]string{
		"USER": "ad'min$X", "PASSWORD": "p#w", "URL": "postgres://ad'min$X:p#w@db/shop", "HOST": "other", "KEY": "-----BEGIN-----\na=\"b\"\n$c $d db\n-----END-----",
		"yaml": "value", "FROM_SHELL": "s", "EMPTY": "",
	}
	if err != nil || !maps.Equal(values, want) {
		t.Errorf("the values are %q (%v)", values, err)
	}
	if !maps.Equal(v.missing, map[string]bool{"NOWHERE": true}) {
		t.Errorf("the missing variables are %v", v.missing)
	}
	for text, line := range map[string]string{"A=1\nB C=2": "line 2 ", "A=\"1\n2\"\nB='3": "line 3 ", "A='1' 2": "line 1 ", "=1": "line 1 "} {
		if values, err := v.parse(text); err == nil || !strings.HasPrefix(err.Error(), line) {
			t.Errorf("%q gives %q, %v", text, values, err)
		}
	}
}

// TestEmptyVariable keeps the difference between an empty value and none.
func TestEmptyVariable(t *testing.T) {
	draft := convert(t, "name: a\nservices: { web: { image: nginx, environment: { DEBUG: \"${NONE}\", MODE: $NONE } } }", Options{DotEnv: "NONE="})
	environment := parse(t, draft).Workloads[0].Intent.Container.Environment
	if _, found := environment["MODE"]; !found || len(environment) != 2 {
		t.Errorf("the variables are %v", environment)
	}
}

func TestRepository(t *testing.T) {
	repository := &model.Repository{Name: "mira/shop", Branch: "main", Directory: "deploy"}
	draft, err := Convert([]byte("services: { web: { build: . }, api: { build: { context: ../api, dockerfile: Dockerfile.api } } }"), Options{Name: "shop", Repository: repository})
	if err != nil {
		t.Fatal(err)
	}
	workloads := parse(t, draft).Workloads
	if api := workloads[0].Intent.Container.Build; *api.GitHub != (model.Repository{Name: "mira/shop", Branch: "main", Directory: "api"}) || api.Dockerfile != "Dockerfile.api" {
		t.Errorf("api builds %+v from %+v", api, api.GitHub)
	}
	if web := workloads[1].Intent.Container.Build; *web.GitHub != *repository {
		t.Errorf("web builds from %+v", web.GitHub)
	}
	if strings.Contains(strings.Join(draft.Notes, " "), "fk deploy") {
		t.Errorf("the notes are %q", draft.Notes)
	}
	if _, err := Convert([]byte("services: { web: { build: ../.. } }"), Options{Name: "shop", Repository: repository}); err == nil {
		t.Error("a build outside the repository is possible")
	}
}
