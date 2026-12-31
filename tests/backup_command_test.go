package tests

import (
	"crypto/ed25519"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"golang.org/x/crypto/ssh"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestBackupCommands(t *testing.T) {
	c := newBackupCluster(t)
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	run := func(want string, arguments ...string) {
		t.Helper()
		if output, err := line.command(arguments...).CombinedOutput(); err != nil || !strings.Contains(string(output), want) {
			t.Errorf("%v: %v, want %q in\n%s", arguments, err, want, output)
		}
	}
	c.applyNotes("", "")
	run("NOT PROTECTED", "backup")

	exported, err := line.command("export", "notes").Output()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "notes.yaml")
	if err := os.WriteFile(file, []byte(strings.Replace(string(exported), "node: arch\n", "node: arch\nbackup: { target: disk }\n", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	run("the backups of the stack", "diff", "-f", file)
	run("Saved.", "apply", "-y", "-f", file)
	run("Nothing to change.", "apply", "-y", "-f", file)
	run(c.target+" on nas", "backup", "target", "list")
	c.waitForBackups(1)

	run("Possible destination: nas", "recovery", "--lost", "arch")
	run("it keeps the backups of the target disk", "recovery", "--lost", "nas")
	run("notes | arch |", "recovery", "--guide")
	viewer := c.commandLine(pb.Role_ROLE_VIEWER)
	if output, err := viewer.command("recovery", "--guide").CombinedOutput(); err == nil || strings.Contains(string(output), "Lost host") {
		t.Fatal("viewer received the guide")
	}
	run("backup on arch is complete", "backup", "now", "notes", "--wait")
	c.write("broken")
	run("restore on arch is complete", "backup", "restore", "notes", "latest", "--yes", "--wait")
	c.wantFile(filepath.Join(c.data, "note"), "first")
	run("fk backup discard notes", "backup", "show", "notes")
	directory := t.TempDir()
	run("extract on nas is complete", "backup", "restore", "notes", "latest", "--node", "nas", "--directory", directory, "--wait")
	c.wantFile(filepath.Join(directory, "data", "note"), "first")
	run("discard on arch is complete", "backup", "discard", "notes", "--yes", "--wait")
	if output, err := line.command("backup", "restore", "notes", "other", "--yes").CombinedOutput(); err == nil || !strings.Contains(string(output), "has no backup other") {
		t.Errorf("an unknown backup: %v, %s", err, output)
	}
}

// TestBackupTargetSecrets checks that a target never shows its keys and keeps them in a change without them.
func TestBackupTargetSecrets(t *testing.T) {
	c := newCluster(t)
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	set := func(input string, arguments ...string) (string, error) {
		command := line.command(append([]string{"backup", "target", "set"}, arguments...)...)
		command.Stdin = strings.NewReader(input)
		output, err := command.CombinedOutput()
		return string(output), err
	}
	bucket := []string{"s3", "cloud", "--endpoint", "s3.example.com", "--bucket", "home", "--access-key", "id"}
	if output, err := set("", bucket...); err == nil || !strings.Contains(output, "secret key") {
		t.Errorf("without a key: %v, %s", err, output)
	}
	if output, err := set("a-secret-key", bucket...); err != nil {
		t.Errorf("%v, %s", err, output)
	}
	if output, err := set("", append(bucket, "--prefix", "fk/")...); err != nil {
		t.Errorf("a change without the key: %v, %s", err, output)
	}
	bucket[3] = "other.example.com"
	if output, err := set("", bucket...); err == nil {
		t.Errorf("another server got the saved key: %s", output)
	}

	_, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		t.Fatal(err)
	}
	public, err := ssh.NewPublicKey(private.Public())
	if err != nil {
		t.Fatal(err)
	}
	hostKey, keyFile := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(public))), filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := set("", "sftp", "box", "--host", "box.lan", "--user", "me", "--directory", "backups", "--host-key", "box.lan "+hostKey, "--key", keyFile); err != nil {
		t.Errorf("%v, %s", err, output)
	}
	targets, err := c.admin.backups().ListBackupTargets(t.Context(), connect.NewRequest(&pb.ListBackupTargetsRequest{}))
	if err != nil || len(targets.Msg.GetTargets()) != 2 {
		t.Fatalf("%v, %v", targets, err)
	}
	box, cloud := targets.Msg.GetTargets()[0].GetSftp(), targets.Msg.GetTargets()[1].GetS3()
	if box.GetPrivateKey() != "" || cloud.GetSecretKey() != "" {
		t.Error("the list shows a key")
	}
	if box.GetHostKey() != hostKey || cloud.GetPrefix() != "fk/" {
		t.Errorf("got %v and %v", box, cloud)
	}
	files, err := filepath.Glob(filepath.Join(c.configuration.Directory, "firekeeper.db*"))
	if err != nil || len(files) == 0 {
		t.Fatalf("%v, %v", files, err)
	}
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil || strings.Contains(string(content), "a-secret-key") || strings.Contains(string(content), "OPENSSH PRIVATE KEY") {
			t.Errorf("%s has a key in plain text, or %v", file, err)
		}
	}
}
