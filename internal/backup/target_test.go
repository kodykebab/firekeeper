package backup

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/kodykebab/firekeeper/internal/model"
)

// TestSFTP covers a target on an SSH server, and a server with another key.
func TestSFTP(t *testing.T) {
	t.Parallel()
	hostKey, userKey := newKey(t), newKey(t)
	host, err := ssh.NewSignerFromSigner(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	user, err := ssh.NewPublicKey(userKey.Public())
	if err != nil {
		t.Fatal(err)
	}
	private, err := ssh.MarshalPrivateKey(userKey, "")
	if err != nil {
		t.Fatal(err)
	}
	port := serveSFTP(t, host, user)
	b := newBench(t)
	b.repository.SFTP = &model.SFTPTarget{
		Host: "127.0.0.1", Port: port, User: "backup", Directory: b.target, PrivateKey: string(pem.EncodeToMemory(private)),
		HostKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(host.PublicKey()))),
	}
	comesBack(t, b)

	other, err := ssh.NewPublicKey(newKey(t).Public())
	if err != nil {
		t.Fatal(err)
	}
	b.repository.SFTP.HostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(other)))
	if _, err := b.do(b.create("two")); err == nil || !strings.Contains(err.Error(), "key mismatch") {
		t.Errorf("a stranger's server gave %v", err)
	}
}

// TestS3 needs a server in FIREKEEPER_TEST_S3, such as http://127.0.0.1:9000, with the bucket "test" and the keys
// "test" and "test-secret".
func TestS3(t *testing.T) {
	t.Parallel()
	endpoint := os.Getenv("FIREKEEPER_TEST_S3")
	if endpoint == "" {
		t.Skip("FIREKEEPER_TEST_S3 is not set")
	}
	b := newBench(t)
	b.repository.S3 = &model.S3Target{Endpoint: endpoint, Bucket: "test", Prefix: "home/", AccessKey: "test", SecretKey: "test-secret"}
	comesBack(t, b)
	b.repository.S3.SecretKey = "wrong"
	if _, err := b.do(b.create("two")); err == nil {
		t.Error("a wrong secret key works")
	}
}

// comesBack makes two backups and reads the second one.
func comesBack(t *testing.T, b *bench) {
	t.Helper()
	b.write("file", strings.Repeat("content ", 1<<20))
	b.must(b.create("one"))
	b.write("other", "more")
	want := tree(t, b.volume)
	if backups := b.must(b.create("two")).Backups; len(backups) != 1 || backups[0].ID != "two" {
		t.Fatalf("got %+v", backups)
	}
	b.must(Job{Extract: &ExtractJob{BackupID: "two", Node: "nas", Directory: "/x", FilesystemUUID: "1b2c3d4e-0000-4000-8000-000000000002"}})
	if got := tree(t, filepath.Join(b.root, TargetDirectory, "data")); got != want {
		t.Error("the content differs")
	}
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// serveSFTP starts an SSH server that lets one key read and write the files of this user.
func serveSFTP(t *testing.T, host ssh.Signer, user ssh.PublicKey) (port int) {
	t.Helper()
	configuration := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if string(key.Marshal()) != string(user.Marshal()) {
			return nil, os.ErrPermission
		}
		return nil, nil
	}}
	configuration.AddHostKey(host)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			socket, err := listener.Accept()
			if err != nil {
				return
			}
			go serveConnection(socket, configuration)
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

func serveConnection(socket net.Conn, configuration *ssh.ServerConfig) {
	defer socket.Close()
	_, channels, requests, err := ssh.NewServerConn(socket, configuration)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for offered := range channels {
		channel, requests, err := offered.Accept()
		if err != nil {
			return
		}
		go func() {
			for request := range requests {
				request.Reply(request.Type == "subsystem", nil)
			}
		}()
		server, err := sftp.NewServer(channel)
		if err != nil {
			return
		}
		go func() {
			server.Serve()
			channel.Close()
		}()
	}
}
