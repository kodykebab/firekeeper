package tests

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	"github.com/kodykebab/firekeeper/internal/controller"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/runtime/fake"
)

func (d device) gitHub() pbconnect.GitHubServiceClient {
	return pbconnect.NewGitHubServiceClient(d.http, remote.URL)
}

const gitHubToken = "github_pat_secret"

// fakeGitHub has the private repository owner/shop.
type fakeGitHub struct {
	mutex sync.Mutex
	// commit is the newest one of the branch main.
	commit string
	// files has the content of each commit.
	files map[string]map[string]string
	pulls []pull
	down  bool
	// downloads counts the archives.
	downloads int
	// statuses holds every status that arrived. readOnly refuses them.
	statuses []status
	onStatus func(status)
	readOnly bool
	isPublic bool
	checks   http.HandlerFunc
}

// status is a commit status in the form of the API.
type status struct {
	Commit, State, Context, Description string
	TargetURL                           string `json:"target_url"`
}

// pull is a pull request in the form of the API.
type pull struct {
	Number int      `json:"number"`
	Title  string   `json:"title"`
	State  string   `json:"state"`
	Head   pullHead `json:"head"`
}

type pullHead struct {
	SHA  string            `json:"sha"`
	Repo map[string]string `json:"repo"`
}

func (g *fakeGitHub) push(commit string, files map[string]string) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	g.commit = strings.Repeat(commit, 40)
	g.files[g.commit] = files
}

// propose opens or changes a pull request.
func (g *fakeGitHub) propose(number int, state, repository, commit string) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	head := pullHead{SHA: strings.Repeat(commit, 40), Repo: map[string]string{"full_name": repository}}
	g.files[head.SHA] = map[string]string{"app/Dockerfile": "change " + commit}
	g.pulls = slices.DeleteFunc(g.pulls, func(old pull) bool { return old.Number == number })
	g.pulls = append(g.pulls, pull{Number: number, Title: "Change " + commit, State: state, Head: head})
	slices.SortFunc(g.pulls, func(a, b pull) int { return b.Number - a.Number })
}

func (g *fakeGitHub) set(change func()) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	change()
}

func (g *fakeGitHub) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	token, path := request.Header.Get("Authorization"), request.URL.EscapedPath()
	switch {
	case g.down:
		writer.WriteHeader(http.StatusBadGateway)
	case token != "" && token != "Bearer "+gitHubToken:
		writer.WriteHeader(http.StatusUnauthorized)
	case path == "/rate_limit":
	case token == "":
		writer.WriteHeader(http.StatusNotFound)
	case request.Method == http.MethodPost && strings.HasPrefix(path, "/repos/owner/shop/statuses/"):
		one := status{Commit: filepath.Base(path)[:1]}
		if err := json.NewDecoder(request.Body).Decode(&one); err != nil || len(one.Description) > 140 {
			writer.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		if g.readOnly {
			writer.WriteHeader(http.StatusForbidden)
			writer.Write([]byte(`{"message":"Resource not accessible by personal access token"}`))
			return
		}
		g.statuses = append(g.statuses, one)
		if g.onStatus != nil {
			g.onStatus(one)
		}
		writer.WriteHeader(http.StatusCreated)
	case request.Method != http.MethodGet:
		writer.WriteHeader(http.StatusMethodNotAllowed)
	case path == "/repos/owner/shop":
		json.NewEncoder(writer).Encode(map[string]string{"visibility": map[bool]string{true: "public", false: "private"}[g.isPublic]})
	case path == "/repos/owner/shop/commits/heads%2Fmain", path == "/repos/owner/shop/commits/HEAD":
		writer.Write([]byte(g.commit))
	case g.checks != nil && (path == "/repos/owner/shop/actions/runs" || strings.HasSuffix(path, "/statuses")):
		g.checks(writer, request)
	case strings.HasPrefix(path, "/repos/owner/shop/commits/"):
		writer.WriteHeader(http.StatusUnprocessableEntity)
	case strings.HasPrefix(path, "/repos/owner/shop/git/commits/") && g.files[filepath.Base(path)] != nil:
		json.NewEncoder(writer).Encode(map[string]any{"message": "Commit " + filepath.Base(path)[:1] + "\n\nWhy.", "author": map[string]string{"name": "Mira"}})
	case path == "/repos/owner/shop/contents/app/.dockerignore" && g.files[request.URL.Query().Get("ref")] != nil:
		writer.Write([]byte("notes\n"))
	case strings.HasPrefix(path, "/repos/owner/shop/contents/"):
		g.contents(writer, strings.TrimPrefix(path, "/repos/owner/shop/contents/"), g.files[request.URL.Query().Get("ref")])
	case strings.HasPrefix(path, "/repos/owner/shop/tarball/") && g.files[filepath.Base(path)] != nil:
		g.downloads++
		http.Redirect(writer, request, "/download/"+filepath.Base(path)+"?token=one-time", http.StatusFound)
	case strings.HasPrefix(path, "/download/"):
		archive(writer, g.files[filepath.Base(path)])
	case path == "/repos/owner/shop/pulls" && request.URL.Query().Get("base") == "main" && request.URL.Query().Get("state") == "open":
		json.NewEncoder(writer).Encode(slices.DeleteFunc(slices.Clone(g.pulls), func(one pull) bool { return one.State != "open" }))
	case strings.HasPrefix(path, "/repos/owner/shop/pulls/"):
		index := slices.IndexFunc(g.pulls, func(one pull) bool { return strconv.Itoa(one.Number) == filepath.Base(path) })
		if index < 0 {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		json.NewEncoder(writer).Encode(g.pulls[index])
	default:
		writer.WriteHeader(http.StatusNotFound)
	}
}

// contents writes a file or the list of a directory.
func (g *fakeGitHub) contents(writer http.ResponseWriter, name string, files map[string]string) {
	if content, isFile := files[name]; isFile {
		writer.Write([]byte(content))
		return
	}
	entries := []map[string]string{}
	for file := range files {
		if below, inside := strings.CutPrefix(file, name+"/"); inside || name == "" {
			first, _, deeper := strings.Cut(below, "/")
			if name == "" {
				first, _, deeper = strings.Cut(file, "/")
			}
			entry := map[string]string{"name": first, "type": "file"}
			if deeper {
				entry["type"] = "dir"
			}
			entries = append(entries, entry)
		}
	}
	if len(entries) == 0 {
		writer.WriteHeader(http.StatusNotFound)
		return
	}
	json.NewEncoder(writer).Encode(entries)
}

func archive(writer http.ResponseWriter, files map[string]string) {
	packed := gzip.NewWriter(writer)
	archive := tar.NewWriter(packed)
	archive.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": "a commit"}})
	archive.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: "owner-shop-1234567/", Mode: 0o755})
	for name, content := range files {
		archive.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "owner-shop-1234567/" + name, Size: int64(len(content)), Mode: 0o644})
		archive.Write([]byte(content))
	}
	archive.Close()
	packed.Close()
}

func repositoryManifest(branch string) string {
	return strings.Replace(appManifest("arch"), "build: {}", "build: { github: owner/shop, branch: "+branch+", directory: app }", 1)
}

func gitHubCluster(t *testing.T) (*cluster, *fakeGitHub) {
	hub := &fakeGitHub{files: map[string]map[string]string{}}
	hub.push("a", map[string]string{"app/Dockerfile": "one", "app/notes": "x", "other": "x"})
	server := httptest.NewServer(hub)
	t.Cleanup(server.Close)
	c := newCluster(t)
	c.stop()
	c.configuration.GitHub = controller.GitHubAPI{URL: server.URL, Interval: 100 * time.Millisecond}
	c.startController()
	return c, hub
}

func newGitHub(t *testing.T) (*cluster, *fakeGitHub, *fake.Containers) {
	c, hub := gitHubCluster(t)
	containers, _ := c.addNode("arch", func(options *agent.Options) {
		options.ImageDirectory, options.VolumeDirectory = t.TempDir(), t.TempDir()
		options.Filesystem = func(string) (string, error) { return testFilesystem, nil }
	})
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	return c, hub, containers
}

func (c *cluster) commit() *pb.Commit {
	c.Helper()
	list, err := c.admin.deploys().List(c.Context(), connect.NewRequest(&pb.DeployServiceListRequest{WorkloadId: c.workload("shop").GetId()}))
	if err != nil {
		c.Fatal(err)
	}
	return list.Msg.GetCommit()
}

func (c *cluster) commitIs(id, problem string) {
	c.Helper()
	defer func() {
		if c.Failed() {
			c.Logf("last: %v", c.commit())
		}
	}()
	c.waitFor("the commit "+id+" with the problem "+problem, func() bool {
		commit := c.commit()
		return !commit.GetBuilding() && commit.GetWaitingFor() == "" && strings.HasPrefix(commit.GetId(), id) && strings.Contains(commit.GetProblem(), problem) && (problem != "" || commit.GetProblem() == "")
	})
}

func (c *cluster) buildCommit() {
	c.Helper()
	_, err := c.admin.deploys().BuildCommit(c.Context(), connect.NewRequest(&pb.BuildCommitRequest{Change: change(), WorkloadId: c.workload("shop").GetId()}))
	if err != nil {
		c.Fatal(err)
	}
}

func TestGitHub(t *testing.T) {
	c, hub, _ := newGitHub(t)
	if _, err := c.apply(c.admin, repositoryManifest("main")); err != nil {
		t.Fatal(err)
	}
	// Without a token, GitHub hides a private repository.
	c.commitIs("", "needs a token")
	_, err := c.admin.gitHub().Connect(t.Context(), connect.NewRequest(&pb.GitHubServiceConnectRequest{Token: "wrong"}))
	wantCode(t, "a wrong token", err, connect.CodeInvalidArgument)
	if _, err := c.admin.gitHub().Connect(t.Context(), connect.NewRequest(&pb.GitHubServiceConnectRequest{Token: gitHubToken})); err != nil {
		t.Fatal(err)
	}
	c.commitIs("aaaa", "")
	first := c.workload("shop").GetImage()
	c.runs(first)

	hub.push("b", map[string]string{"app/Dockerfile": "two"})
	c.commitIs("bbbb", "")
	second := c.workload("shop").GetImage()
	if second == first {
		t.Error("the new commit has the image of the old one")
	}
	c.runs(second)
	list, err := c.admin.deploys().List(t.Context(), connect.NewRequest(&pb.DeployServiceListRequest{WorkloadId: c.lastID}))
	if err != nil || len(list.Msg.GetDeploys()) != 2 || list.Msg.GetDeploys()[0].GetActor() != "owner/shop@bbbbbbb" {
		t.Errorf("deploys %v, %v", list, err)
	}
	if source := list.Msg.GetDeploys()[0].GetCommit(); source.GetRepository() != "owner/shop" || source.GetTitle() != "Commit b" || source.GetAuthor() != "Mira" {
		t.Errorf("the source of the deploy is %v", source)
	}

	// A rollback stays until the next commit.
	workload := c.workload("shop")
	if _, err := c.admin.deploys().Rollback(t.Context(), connect.NewRequest(&pb.RollbackRequest{Change: change(), Target: &pb.Target{
		WorkloadId: workload.GetId(), ExpectedGeneration: workload.GetGeneration(),
	}})); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	c.runs(first)
	c.buildCommit()
	c.runs(second)

	// A failure of GitHub changes nothing, and neither does a restart.
	hub.set(func() { hub.down = true })
	c.stop()
	c.startController()
	time.Sleep(300 * time.Millisecond)
	c.commitIs("bbbb", "")
	downloads := 0
	hub.set(func() { hub.down, downloads = false, hub.downloads })
	time.Sleep(300 * time.Millisecond)
	hub.set(func() {
		if hub.downloads != downloads {
			t.Error("a restart built the same commit again")
		}
	})
}

func TestGitHubProblems(t *testing.T) {
	c, hub, _ := newGitHub(t)
	log := c.captureLog()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	if _, err := c.admin.gitHub().Connect(t.Context(), connect.NewRequest(&pb.GitHubServiceConnectRequest{Token: gitHubToken})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, repositoryManifest("main")); err != nil {
		t.Fatal(err)
	}
	c.commitIs("aaaa", "")
	good := c.workload("shop")

	hub.push("b", map[string]string{"other": "x"})
	c.commitIs("bbbb", "directory of the app does not exist")
	if commit := c.commit(); commit.GetRetryAt() != nil {
		t.Errorf("a repeat would fail again, but it comes at %v", commit.GetRetryAt())
	}
	// Another place in the repository needs no new container.
	if _, err := c.apply(c.admin, repositoryManifest("missing")); err != nil {
		t.Fatal(err)
	}
	c.commitIs("bbbb", "has no branch missing")
	if now := c.workload("shop"); now.GetImage() != good.GetImage() || now.GetGeneration() != good.GetGeneration()+1 {
		t.Errorf("the workload has generation %d and %s", now.GetGeneration(), now.GetImage())
	}
	hub.push("c", map[string]string{"app/Dockerfile": "three"})
	if _, err := c.apply(c.admin, repositoryManifest("main")); err != nil {
		t.Fatal(err)
	}
	c.commitIs("cccc", "")

	// An admin of the stack must not read other repositories with the token of the cluster.
	key := newKey(t)
	id, err := enroll(c, key, c.invite(pb.Role_ROLE_VIEWER, true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.identities().Grant(t.Context(), connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_ADMIN, Stack: "shop"}})); err != nil {
		t.Fatal(err)
	}
	owner := c.device(key)
	_, err = c.apply(owner, strings.Replace(repositoryManifest("main"), "owner/shop", "owner/other", 1))
	wantCode(t, "another repository", err, connect.CodePermissionDenied)
	if _, err := c.apply(owner, strings.Replace(repositoryManifest("main"), "64Mi", "65Mi", 1)); err != nil {
		t.Errorf("a change of the memory: %v", err)
	}
	if text := log.String(); strings.Contains(text, gitHubToken) || strings.Contains(text, "one-time") {
		t.Error("the log has a token")
	}
}
