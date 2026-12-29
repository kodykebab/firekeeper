package source

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Database is a database that an app can use.
type Database string

const (
	PostgreSQL Database = "postgres"
	Redis      Database = "redis"
)

// Findings say how to build an app and what it seems to need. A person checks them.
type Findings struct {
	Dockerfile bool
	// Language is what the buildpacks find. It is empty when they cannot build the app.
	Language string
	// Functions means that each file seems to be a function.
	Functions bool
	// Port is zero when the source does not say it.
	Port      uint16
	MemoryMiB int
	Needs     []Need
	// ComposeFile is the name of a compose file, or empty.
	ComposeFile string
}

// Need is a database that the source mentions.
type Need struct {
	Database Database
	File     string
}

// Buildable reports whether Firekeeper knows how to build the app.
func (f Findings) Buildable() bool { return f.Dockerfile || f.Language != "" || f.Functions }

const (
	// buildpackPort is what the app gets in PORT. Functions answer there too.
	buildpackPort      = 8080
	defaultMemoryMiB   = 512
	functionsMemoryMiB = 128
	javaMemoryMiB      = 1024
)

const (
	java        = "Java"
	packageFile = "package.json"
)

// languages maps the files that the buildpacks look for, in the order of the builder. The first one builds the app.
var languages = []struct{ file, language string }{
	{"Gemfile", "Ruby"},
	{"*.csproj", ".NET"},
	{"go.mod", "Go"},
	{"requirements.txt", "Python"}, {"pyproject.toml", "Python"}, {"Pipfile", "Python"},
	{"composer.json", "PHP"},
	{"pom.xml", java}, {"build.gradle", java}, {"build.gradle.kts", java},
	{packageFile, "Node.js"},
}

// ComposeFiles are the names that compose looks for, in its order.
var ComposeFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// libraries are the packages that connect to a database, as the languages name them.
var libraries = []struct {
	database Database
	pattern  *regexp.Regexp
}{
	{PostgreSQL, regexp.MustCompile(`(?m)"(pg|postgres|pg-promise|@prisma/adapter-pg|ext-pgsql|ext-pdo_pgsql)"\s*:|github\.com/(lib/pq|jackc/pgx)\b|org\.postgresql|\bNpgsql\b|^\s*gem\s+["']pg["']|^[\s"']*(psycopg|asyncpg|pg8000)`)},
	{Redis, regexp.MustCompile(`(?m)"(redis|ioredis|iovalkey|bullmq|predis/predis|ext-redis)"\s*:|github\.com/(redis/go-redis|go-redis/redis|valkey-io/valkey-go|gomodule/redigo)\b|\bjedis\b|\blettuce-core\b|spring-boot-starter-data-redis|StackExchange\.Redis|^\s*gem\s+["'](redis|sidekiq)["']|^[\s"']*(redis|valkey)\b`)},
}

// Inspect reads the files that say how to build an app. The names are those of its directory.
func Inspect(names []string, read func(name string) ([]byte, error)) (Findings, error) {
	found := Findings{MemoryMiB: defaultMemoryMiB}
	if found.Dockerfile = slices.Contains(names, "Dockerfile"); found.Dockerfile {
		content, err := read("Dockerfile")
		if err != nil {
			return Findings{}, err
		}
		found.Port = exposedPort(string(content))
	}
	for _, name := range ComposeFiles {
		if found.ComposeFile == "" && slices.Contains(names, name) {
			found.ComposeFile = name
		}
	}
	for _, known := range languages {
		index := slices.IndexFunc(names, func(name string) bool { matches, _ := path.Match(known.file, name); return matches })
		if index < 0 {
			continue
		}
		content, err := read(names[index])
		if err != nil {
			return Findings{}, err
		}
		found.addNeeds(names[index], content)
		if known.file == packageFile && !found.Dockerfile && found.Language == "" && !startsApp(names, content) && hasFunction(names) {
			continue
		}
		if !found.Dockerfile && found.Language == "" {
			found.Language, found.Port = known.language, buildpackPort
		}
		if known.language == java {
			found.MemoryMiB = javaMemoryMiB
		}
	}
	if !found.Buildable() && hasFunction(names) {
		found.Functions, found.Port, found.MemoryMiB = true, buildpackPort, functionsMemoryMiB
	}
	return found, nil
}

var (
	functionFile = regexp.MustCompile(`^[^_.].*\.m?[jt]s$`)
	// noFunctionFile has the same names as the server of the functions.
	noFunctionFile = regexp.MustCompile(`\.(d|test|spec|config)\.m?[jt]s$`)
)

func hasFunction(names []string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return functionFile.MatchString(name) && !noFunctionFile.MatchString(name) })
}

// startsApp reports whether the buildpacks find a start command for the package.
func startsApp(names []string, content []byte) bool {
	var settings struct {
		Main    string
		Scripts struct{ Start string }
	}
	if json.Unmarshal(content, &settings) != nil || settings.Main != "" || settings.Scripts.Start != "" {
		return true
	}
	return slices.ContainsFunc([]string{"Procfile", "server.js", "app.js", "main.js", "index.js"}, func(name string) bool { return slices.Contains(names, name) })
}

func (f *Findings) addNeeds(file string, content []byte) {
	for _, library := range libraries {
		known := slices.ContainsFunc(f.Needs, func(need Need) bool { return need.Database == library.database })
		if !known && library.pattern.Match(content) {
			f.Needs = append(f.Needs, Need{Database: library.database, File: file})
		}
	}
}

// exposedPort returns the first port of the last stage, or zero. A port behind a variable stays unknown.
func exposedPort(dockerfile string) (port uint16) {
	for line := range strings.Lines(dockerfile) {
		words := strings.Fields(line)
		if len(words) < 2 {
			continue
		}
		switch strings.ToUpper(words[0]) {
		case "FROM":
			port = 0
		case "EXPOSE":
			number, protocol, _ := strings.Cut(words[1], "/")
			if value, err := strconv.ParseUint(number, 10, 16); err == nil && port == 0 && !strings.EqualFold(protocol, "udp") {
				port = uint16(value)
			}
		}
	}
	return port
}
