package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	kopia "github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/repo"

	"github.com/kodykebab/firekeeper/internal/model"
)

const manifestText = `apiVersion: firekeeper/v1
kind: Stack
name: notes
node: nas
volumes:
  data: { directory: /srv/notes, filesystem: 1b2c3d4e-0000-4000-8000-000000000001 }
workloads:
  web:
    container:
      image: docker.io/library/busybox:1.37
      memory: 64Mi
      mounts: [{ volume: data, path: /data }]
`

// bench is an agent with one stack, one volume and a target in a directory.
type bench struct {
	t          *testing.T
	root       string
	volume     string
	target     string
	repository model.BackupRepository
	agent      Agent
	problem    string
}

func newBench(t *testing.T) *bench {
	t.Helper()
	// The path of a socket has a limit of about 100 characters.
	root, err := os.MkdirTemp("/tmp", "fk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	b := &bench{t: t, root: root, volume: filepath.Join(root, VolumeDirectory, "data"), target: t.TempDir(),
		repository: model.BackupRepository{Path: "notes-1", Password: "a random key"}}
	for _, directory := range []string{b.volume, filepath.Join(root, SocketDirectory), filepath.Join(root, TargetDirectory)} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	b.agent = Agent{
		Dump:     func(_ context.Context, workload string, output io.Writer) error { return errors.New("no dump") },
		Freeze:   func(context.Context) error { return nil },
		Thaw:     func(context.Context) error { return nil },
		Snapshot: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("a sealed snapshot")), nil },
	}
	return b
}

func (b *bench) do(job Job) (Result, error) {
	b.t.Helper()
	job.Repository = b.repository
	b.agent.Blobs = Store{Directory: b.target, Path: b.repository.Path, Problem: func() string { return b.problem }}
	return Do(b.t.Context(), filepath.Join(b.root, SocketDirectory), job, b.agent, (&Helper{Root: b.root}).Run)
}

func (b *bench) must(job Job) Result {
	b.t.Helper()
	result, err := b.do(job)
	if err != nil {
		b.t.Fatal(err)
	}
	return result
}

func (b *bench) create(id string, dumps ...string) Job {
	return Job{Create: &CreateJob{ID: id, Volumes: []string{"data"}, Dumps: dumps, Manifest: manifestText, Keep: model.Keep{Daily: 7}}}
}

func (b *bench) write(name, content string) {
	b.t.Helper()
	path := filepath.Join(b.volume, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o640)); err != nil {
		b.t.Fatal(err)
	}
}

// tree describes the files below a directory, without what Firekeeper keeps there.
func tree(t *testing.T, directory string) string {
	t.Helper()
	var result strings.Builder
	err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(directory, path)
		if strings.HasPrefix(name, ownPrefix) {
			return fs.SkipDir
		}
		information, err := entry.Info()
		if err != nil {
			return err
		}
		result.WriteString(name + " " + information.Mode().String())
		switch {
		case entry.Type()&fs.ModeSymlink != 0:
			link, _ := os.Readlink(path)
			result.WriteString(" -> " + link)
		case entry.Type().IsRegular():
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			result.WriteString(" " + information.ModTime().UTC().Format(time.RFC3339Nano) + " " + string(content))
		}
		result.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result.String()
}

func TestBackupAndRestore(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.agent.Dump = func(_ context.Context, workload string, output io.Writer) error {
		_, err := io.WriteString(output, "dump of "+workload)
		return err
	}
	b.write("a/b/deep", "deep")
	b.write("secret", "very secret text")
	b.write("cache/CACHEDIR.TAG", "Signature: 8a477f597d28d172789f06886806bc55")
	b.write("cache/data", "looks like a cache")
	b.write(".kopiaignore", "*\n")
	if err := errors.Join(os.Symlink("a/b/deep", filepath.Join(b.volume, "link")), os.Mkdir(filepath.Join(b.volume, "empty"), 0o700), os.Chmod(b.volume, 0o711)); err != nil {
		t.Fatal(err)
	}
	first := tree(t, b.volume)
	result := b.must(b.create("one", "db"))
	if len(result.Backups) != 1 || result.Backups[0].ID != "one" || strings.Join(result.Backups[0].Volumes, "") != "data" || strings.Join(result.Backups[0].Dumps, "") != "db" {
		t.Fatalf("got %+v", result.Backups)
	}

	if got, _ := os.ReadFile(filepath.Join(b.target, "notes-1", snapshotName+".f")); string(got) != "a sealed snapshot" {
		t.Errorf("the snapshot of the controller is %q", got)
	}

	t.Run("nothing readable in the target", func(t *testing.T) {
		filepath.WalkDir(b.target, func(path string, entry fs.DirEntry, err error) error {
			if content, _ := os.ReadFile(path); bytes.Contains(content, []byte("very secret")) || strings.Contains(path, "secret") {
				t.Error("readable text in", path)
			}
			return err
		})
		b.repository.Password = "another key"
		if _, err := b.do(b.create("two")); err == nil {
			t.Error("a wrong key opens the repository")
		}
		b.repository.Password = "a random key"
	})

	if err := os.RemoveAll(filepath.Join(b.volume, "a")); err != nil {
		t.Fatal(err)
	}
	b.write("secret", "changed")
	b.write("new", "new")
	second := tree(t, b.volume)

	b.must(Job{Restore: &RestoreJob{BackupID: "one", ID: "r1", Volumes: []string{"data"}}})
	if got := tree(t, b.volume); got != second {
		t.Errorf("the copy changed the files of the app:\n%s", got)
	}
	if _, err := b.do(Job{Restore: &RestoreJob{BackupID: "none", ID: "r2", Volumes: []string{"data"}}}); err == nil {
		t.Error("an unknown backup was restored")
	}
	if left, _ := filepath.Glob(filepath.Join(b.volume, newPrefix+"*")); len(left) > 0 {
		t.Errorf("a failed restore left %v", left)
	}
	// A second run after a lost reply starts again.
	b.must(Job{Restore: &RestoreJob{BackupID: "one", ID: "r1", Volumes: []string{"data"}}})
	b.must(Job{Swap: &SwapJob{ID: "r1", Volumes: []string{"data"}}})
	if got := tree(t, b.volume); got != first {
		t.Errorf("got\n%s\nwant\n%s", got, first)
	}
	before := filepath.Join(b.volume, beforePrefix+"r1")
	if got := tree(t, before); got != second {
		t.Errorf("the old content is\n%s\nwant\n%s", got, second)
	}
	b.must(Job{Swap: &SwapJob{ID: "r1", Volumes: []string{"data"}}})
	if got := tree(t, b.volume); got != first {
		t.Error("a second swap changed something")
	}

	// Five files of the volume and the manifest.
	if result = b.must(b.create("three")); result.Backups[0].Files != 6 {
		t.Errorf("the backup has %d files, so it holds the old content too", result.Backups[0].Files)
	}
	b.must(Job{Discard: &DiscardJob{Volumes: []string{"data"}}})
	if _, err := os.Stat(before); !errors.Is(err, os.ErrNotExist) {
		t.Error("the old content is still there")
	}

	target := filepath.Join(b.root, TargetDirectory)
	job := Job{Extract: &ExtractJob{BackupID: "three", Node: "attic", Directory: "/mnt/notes", FilesystemUUID: "1b2c3d4e-0000-4000-8000-000000000002"}}
	b.must(job)
	if got := tree(t, filepath.Join(target, "data")); got != first {
		t.Errorf("got\n%s\nwant\n%s", got, first)
	}
	moved, _ := os.ReadFile(filepath.Join(target, manifestName))
	for _, want := range []string{"node: attic", "directory: /mnt/notes/data", "000000000002"} {
		if !strings.Contains(string(moved), want) {
			t.Errorf("the manifest has no %q:\n%s", want, moved)
		}
	}
	if _, err := b.do(job); err == nil {
		t.Error("a restore wrote into a directory with files")
	}
}

// TestDumpInBackup covers the content of a dump and a command that fails after some output.
func TestDumpInBackup(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	dump := strings.Repeat("a line of the dump\n", 400_000)
	var failure error
	b.agent.Dump = func(_ context.Context, _ string, output io.Writer) error {
		_, err := io.WriteString(output, dump)
		return errors.Join(err, failure)
	}
	b.must(b.create("good", "db"))
	failure = errors.New("pg_dump: error: connection lost")
	if _, err := b.do(b.create("bad", "db")); !errors.Is(err, failure) {
		t.Errorf("got %v", err)
	}
	complete, runs := dump, 0
	dump = ""
	b.agent.Dump = func(context.Context, string, io.Writer) error {
		runs++
		return failure
	}
	if _, err := b.do(b.create("silent", "db")); !errors.Is(err, failure) || runs != 1 {
		t.Errorf("a command that fails without output: %v after %d runs", err, runs)
	}
	dump, failure = complete, nil
	b.agent.Dump = func(_ context.Context, _ string, output io.Writer) error {
		_, err := io.WriteString(output, dump)
		return err
	}
	if backups := b.must(b.create("later", "db")).Backups; len(backups) != 2 || backups[0].ID != "later" || backups[1].ID != "good" {
		t.Errorf("got %+v", backups)
	}
	b.must(Job{Extract: &ExtractJob{BackupID: "later", Node: "nas", Directory: "/x", FilesystemUUID: "1b2c3d4e-0000-4000-8000-000000000002"}})
	if got, _ := os.ReadFile(filepath.Join(b.root, TargetDirectory, dumpsName, "db")); string(got) != dump {
		t.Errorf("the dump has %d bytes", len(got))
	}
}

// TestFrozenCopyWins changes a file after the first copy, without a new time or size.
func TestFrozenCopyWins(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.write("page", "old")
	at := time.Now().Add(-time.Hour)
	path := filepath.Join(b.volume, "page")
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	var steps []string
	b.agent.Freeze = func(context.Context) error {
		steps = append(steps, "freeze")
		return errors.Join(os.WriteFile(path, []byte("new"), 0), os.Chtimes(path, at, at))
	}
	b.agent.Thaw = func(context.Context) error {
		steps = append(steps, "thaw")
		return os.WriteFile(path, []byte("later"), 0)
	}
	b.must(b.create("one"))
	b.must(Job{Extract: &ExtractJob{BackupID: "one", Node: "nas", Directory: "/x", FilesystemUUID: "1b2c3d4e-0000-4000-8000-000000000002"}})
	if got, _ := os.ReadFile(filepath.Join(b.root, TargetDirectory, "data/page")); string(got) != "new" {
		t.Errorf("the backup has %q", got)
	}
	if strings.Join(steps, " ") != "freeze thaw" {
		t.Errorf("got %v", steps)
	}
}

func TestFailures(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.write("file", "content")
	b.must(b.create("one"))

	refusal := errors.New("the container does not freeze")
	b.agent.Freeze = func(context.Context) error { return refusal }
	if _, err := b.do(b.create("two")); !errors.Is(err, refusal) {
		t.Errorf("got %v", err)
	}
	b.agent.Freeze = func(context.Context) error { return nil }

	if err := os.Chmod(filepath.Join(b.volume, "file"), 0); err != nil {
		t.Fatal(err)
	}
	b.write("other", "changed")
	if os.Getuid() != 0 {
		// The unreadable file did not change, but a copy must not hide that it is damaged.
		b.write("closed", "x")
		os.Chmod(filepath.Join(b.volume, "closed"), 0)
		if _, err := b.do(b.create("three")); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("a file that nobody can read gave %v", err)
		}
		os.Chmod(filepath.Join(b.volume, "closed"), 0o600)
	}
	os.Chmod(filepath.Join(b.volume, "file"), 0o600)
	if backups := b.must(b.create("four")).Backups; len(backups) != 2 || backups[0].ID != "four" || backups[1].ID != "one" {
		t.Errorf("got %+v", backups)
	}

	if _, err := Do(t.Context(), filepath.Join(b.root, SocketDirectory), b.create("five"), b.agent, func(context.Context) error { return nil }); err == nil {
		t.Error("a helper without a result is a success")
	}
}

// hugeFile is larger than each disk.
type hugeFile struct{ kopia.File }

func (hugeFile) Size() int64 { return 1 << 60 }

func TestTooLittleSpace(t *testing.T) {
	t.Parallel()
	if err := enoughSpace(t.Context(), t.TempDir(), hugeFile{}); err == nil || !strings.Contains(err.Error(), "MiB free") {
		t.Errorf("a file that does not fit: %v", err)
	}
	if err := enoughSpace(t.Context(), t.TempDir()); err != nil {
		t.Error(err)
	}
}

// TestHelperEndsWithAgent covers a helper that waits for an agent that is gone.
func TestHelperEndsWithAgent(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.write("file", "content")
	ctx, cancel := context.WithCancel(t.Context())
	b.agent.Freeze = func(ctx context.Context) error {
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}
	ended := make(chan error, 1)
	b.agent.Blobs = Store{Directory: b.target, Path: b.repository.Path, Problem: func() string { return "" }}
	job := b.create("one")
	job.Repository = b.repository
	_, err := Do(ctx, filepath.Join(b.root, SocketDirectory), job, b.agent, func(ctx context.Context) error {
		// The helper does not get the end of this context, as in a container.
		go func() { ended <- (&Helper{Root: b.root}).Run(context.WithoutCancel(ctx)) }()
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Error("the helper still runs")
	}
}

// TestInterruptedSwap covers an end of the helper after each move.
func TestInterruptedSwap(t *testing.T) {
	t.Parallel()
	old, restored := []string{"a", "both", "c", "d"}, []string{"both", "x", "y"}
	for moved := 0; moved <= len(old)+len(restored); moved++ {
		volume := t.TempDir()
		waiting, ready, before := filepath.Join(volume, newPrefix+"r"), filepath.Join(volume, readyPrefix+"r"), filepath.Join(volume, beforePrefix+"r")
		fill := func(directory, content string, names []string) {
			os.MkdirAll(directory, 0o755)
			for _, name := range names {
				if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if down := min(moved, len(old)); moved <= len(old) {
			fill(volume, "old", old[down:])
			fill(waiting, "restored", restored)
			if moved > 0 {
				fill(before, "old", old[:down])
			}
		} else {
			up := moved - len(old)
			fill(before, "old", old)
			fill(ready, "restored", restored[up:])
			fill(volume, "restored", restored[:up])
		}
		os.Mkdir(filepath.Join(volume, lostAndFound), 0o700)
		if err := swapVolume(volume, "r"); err != nil {
			t.Fatalf("after %d moves: %v", moved, err)
		}
		check := func(directory, content string, names []string) {
			for _, name := range names {
				if got, _ := os.ReadFile(filepath.Join(directory, name)); string(got) != content {
					t.Errorf("after %d moves: %s in %s is %q", moved, name, filepath.Base(directory), got)
				}
			}
		}
		check(volume, "restored", restored)
		check(before, "old", old)
		if entries, _ := os.ReadDir(volume); len(entries) != len(restored)+2 {
			t.Errorf("after %d moves the volume has %d entries", moved, len(entries))
		}
	}
}

// TestSwapWithoutContent must not look like a restore that worked. A second run after a complete one does nothing.
func TestSwapWithoutContent(t *testing.T) {
	volume := t.TempDir()
	if err := swapVolume(volume, "r"); err == nil {
		t.Error("the swap of nothing worked")
	}
	if err := os.Mkdir(filepath.Join(volume, newPrefix+"r"), 0o700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := swapVolume(volume, "r"); err != nil {
			t.Error(err)
		}
	}
}

// zeros never ends, like a snapshot that is too large.
type zeros struct{}

func (zeros) Read(to []byte) (int, error) { clear(to); return len(to), nil }

func TestSnapshotTooLarge(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.write("file", "text")
	b.agent.Snapshot = func() (io.ReadCloser, error) { return io.NopCloser(io.LimitReader(zeros{}, maximumBlobBytes+1)), nil }
	result, err := b.do(b.create("one"))
	if err == nil || !strings.Contains(err.Error(), "larger than 128 MiB") || len(result.Backups) != 1 {
		t.Errorf("got %+v, %v", result.Backups, err)
	}
	if _, err := os.Stat(filepath.Join(b.target, "notes-1", snapshotName+".f")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a part of the snapshot is there: %v", err)
	}
}

func TestStore(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	outside := filepath.Join(directory, "outside")
	os.WriteFile(outside, []byte("private"), 0o600)
	problem := ""
	routes := http.NewServeMux()
	routes.Handle("/blobs/{blob...}", Store{Directory: directory, Path: "one", Problem: func() string { return problem }})
	for _, name := range []string{"..%2Foutside", "%2E%2E", ".hidden", "a%2Fb", "a%00", strings.Repeat("a", 300)} {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
			request, err := http.NewRequest(method, "/blobs/"+name+"?offset=0&length=-1", strings.NewReader("x"))
			if err != nil {
				t.Fatal(err)
			}
			answer := &recorder{header: http.Header{}}
			routes.ServeHTTP(answer, request)
			if answer.status == 0 || answer.status == http.StatusOK || strings.Contains(answer.String(), "private") {
				t.Errorf("%s %s: got %d %q", method, name, answer.status, answer.String())
			}
		}
	}
	if content, _ := os.ReadFile(outside); string(content) != "private" {
		t.Error("a file outside the repository changed")
	}
	problem = "the disk is gone"
	request, _ := http.NewRequest(http.MethodPut, "/blobs/good", strings.NewReader("x"))
	answer := &recorder{header: http.Header{}}
	routes.ServeHTTP(answer, request)
	if answer.status != http.StatusInternalServerError || !strings.Contains(answer.String(), problem) {
		t.Errorf("a missing disk gave %d %q", answer.status, answer.String())
	}
}

// TestClean deletes a backup of another day. The remaining one must still come back.
func TestClean(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.write("file", "old")
	b.must(b.create("old"))
	b.write("file", "new")
	b.must(b.create("new"))
	want := tree(t, b.volume)
	b.agent.Freeze = func(ctx context.Context) error {
		helper := &Helper{Root: b.root, agent: dialAgent(filepath.Join(b.root, SocketDirectory, socketName))}
		return helper.use(ctx, b.repository, false, func(ctx context.Context, opened repo.DirectRepository) error {
			return repo.WriteSession(ctx, opened, repo.WriteSessionOptions{}, func(ctx context.Context, writer repo.RepositoryWriter) error {
				return clean(ctx, writer, []string{"new"})
			})
		})
	}
	b.must(b.create("third"))
	b.agent.Freeze = func(context.Context) error { return nil }
	if backups := b.must(b.create("fourth")).Backups; len(backups) != 3 || backups[2].ID != "new" {
		t.Errorf("got %+v", backups)
	}
	extract := Job{Extract: &ExtractJob{BackupID: "old", Node: "nas", Directory: "/x", FilesystemUUID: "1b2c3d4e-0000-4000-8000-000000000002"}}
	if _, err := b.do(extract); err == nil {
		t.Error("the old backup is still there")
	}
	extract.Extract.BackupID = "new"
	b.must(extract)
	if got := tree(t, filepath.Join(b.root, TargetDirectory, "data")); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

type recorder struct {
	strings.Builder
	header http.Header
	status int
}

func (r *recorder) Header() http.Header    { return r.header }
func (r *recorder) WriteHeader(status int) { r.status = status }

func TestKept(t *testing.T) {
	t.Parallel()
	var backups []model.Backup
	newest := time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC)
	for day := range 400 {
		at := newest.AddDate(0, 0, -day)
		backups = append(backups, model.Backup{ID: at.Format(time.DateOnly), At: at}, model.Backup{ID: "older on " + at.Format(time.DateOnly), At: at.Add(-time.Hour)})
	}
	count := map[string]bool{}
	for _, id := range kept(backups, model.Keep{Daily: 3, Weekly: 2, Monthly: 3}) {
		count[id] = true
	}
	for _, want := range []string{"2026-12-28", "older on 2026-12-28", "2026-12-27", "2026-12-26", "2026-11-30", "2026-10-31"} {
		if !count[want] {
			t.Errorf("%s is gone", want)
		}
	}
	if len(count) != 6 {
		t.Errorf("kept %v", count)
	}
	if ids := kept(backups, model.Keep{}); len(ids) != 2 || ids[0] != "2026-12-28" || ids[1] != "older on 2026-12-28" {
		t.Errorf("without a rule, got %v", ids)
	}
	if ids := kept(nil, model.Keep{Daily: 7}); len(ids) != 0 {
		t.Errorf("got %v", ids)
	}
}
