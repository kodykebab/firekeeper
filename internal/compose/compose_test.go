package compose

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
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

func TestVariables(t *testing.T) {
	v := variables{values: map[string]string{"SET": "a", "NONE": ""}, used: map[string]bool{}, missing: map[string]bool{}}
	for text, want := range map[string]string{
		"$SET-${SET}": "a-a", "$$SET": "$SET", "${NONE:-b}": "b", "${NONE-b}": "", "${OTHER-b}": "b", "${OTHER:-${SET}c}": "ac", "${SET:+d}": "d", "${NONE:+d}": "", "cost 5$": "cost 5$",
	} {
		if got := v.expand(text); got != want {
			t.Errorf("%s is %q, want %q", text, got, want)
		}
	}
	if v.expand("${GONE}"); !slices.Equal(slices.Collect(maps.Keys(v.missing)), []string{"GONE"}) {
		t.Errorf("the missing variables are %v", v.missing)
	}
}
