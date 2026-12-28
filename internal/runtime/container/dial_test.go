package container

import (
	"context"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/backup"
	"github.com/kodykebab/firekeeper/internal/model"
)

// TestMain lets the test program be its own dial helper and the program of the backup helper.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == backup.Command {
		if err := backup.Main(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) == 3 && os.Args[1] == DialCommand {
		if err := RunDialHelper(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestDial(t *testing.T) {
	t.Parallel()
	driver := newDriver(t)
	digest, err := driver.Pull(t.Context(), image)
	if err != nil {
		t.Fatal(err)
	}
	wanted := request(driver, `echo hello > /tmp/answer; exec nc -ll -p 8080 -e cat /tmp/answer`)
	wanted.Image, wanted.Intent.Container.User = digest, "70"
	id, err := driver.Create(t.Context(), wanted)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := driver.Dial(t.Context(), id, 8080); err == nil {
		t.Error("a connection to a container that does not run")
	}
	if err := driver.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, driver, model.ObservedRunning)
	time.Sleep(time.Second)
	started := time.Now()
	connection, err := driver.Dial(t.Context(), id, 8080)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("connected in %s", time.Since(started))
	defer connection.Close()
	started = time.Now()
	second, err := driver.Dial(t.Context(), id, 8080)
	if err != nil {
		t.Fatal(err)
	}
	second.Close()
	t.Logf("connected again in %s", time.Since(started))
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	answer := make([]byte, 6)
	if _, err := io.ReadFull(connection, answer); err != nil || string(answer) != "hello\n" {
		t.Errorf("read %q, %v", answer, err)
	}
	if _, err := driver.Dial(t.Context(), id, 8081); err == nil {
		t.Error("a connection to a closed port")
	} else {
		t.Log(err)
	}
	expired, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := driver.Dial(expired, id, 8080); err == nil {
		t.Error("a connection after the end of the context")
	}
	stranger := &Driver{client: driver.client, authority: "another"}
	if _, err := stranger.Dial(t.Context(), id, 8080); err == nil {
		t.Error("a connection to a container of another authority")
	}
}
