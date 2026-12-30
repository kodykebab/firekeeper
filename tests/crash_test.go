package tests

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// killable runs the controller as a process of its own.
type killable struct {
	*cluster
	program, path string
	process       *exec.Cmd
}

func newKillable(t *testing.T) *killable {
	c := newCluster(t)
	c.addNode("arch")
	return c.runApart()
}

// runApart replaces the controller in the test process. FIREKEEPER_TEST_CONTROLLER names the
// program for a host without Go.
func (c *cluster) runApart() *killable {
	c.Helper()
	k := &killable{cluster: c, program: os.Getenv("FIREKEEPER_TEST_CONTROLLER"), path: filepath.Join(c.TempDir(), "controller.yaml")}
	if k.program == "" {
		k.program = filepath.Join(c.TempDir(), "controller")
		if output, err := exec.Command("go", "build", "-o", k.program, "../cmd/firekeeper-controller").CombinedOutput(); err != nil {
			c.Fatalf("%v: %s", err, output)
		}
	}
	// The build can take long. Without a controller, the agent would wait longer and longer between its attempts.
	c.stop()
	if err := c.configuration.Save(k.path); err != nil {
		c.Fatal(err)
	}
	k.start()
	c.Cleanup(k.kill)
	return k
}

func (k *killable) start() {
	k.Helper()
	k.process = exec.Command(k.program, "-config", k.path)
	if testing.Verbose() {
		k.process.Stderr = os.Stderr
	}
	if err := k.process.Start(); err != nil {
		k.Fatal(err)
	}
	k.waitFor("the controller listens", func() bool {
		connection, err := net.Dial("tcp", k.configuration.Listen[0])
		if err == nil {
			connection.Close()
		}
		return err == nil
	})
}

func (k *killable) kill() {
	k.process.Process.Kill()
	k.process.Wait()
}

// TestControllerCrash kills the process around a commit.
func TestControllerCrash(t *testing.T) {
	k := newKillable(t)
	lost, saved := 0, 0
	for round := range 20 {
		name := fmt.Sprintf("stack-%d", round)
		text := manifestOf(name, "arch", "web:1") + "  api:\n    container: { image: api, memory: 8Mi }\n  db:\n    container: { image: db, memory: 8Mi }\n"
		request := connect.NewRequest(&pb.ApplyRequest{Change: change(), Manifest: text, Revisions: map[string]uint64{name: 0}})
		replied := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := k.admin.stacks().Apply(ctx, request)
			replied <- err
		}()
		time.Sleep(rand.N(4 * time.Millisecond))
		k.kill()
		firstReply := <-replied
		k.start()

		before, err := k.admin.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: name}))
		switch {
		case connect.CodeOf(err) == connect.CodeNotFound:
			lost++
			if firstReply == nil {
				t.Fatalf("round %d: a confirmed apply is gone", round)
			}
		case err != nil:
			t.Fatal(err)
		default:
			saved++
			if count := len(before.Msg.GetStack().GetWorkloads()); count != 3 {
				t.Fatalf("round %d: a partial stack with %d workloads", round, count)
			}
		}
		again, err := k.admin.stacks().Apply(t.Context(), connect.NewRequest(request.Msg))
		if err != nil || len(again.Msg.GetJobIds()) != 3 {
			t.Fatalf("round %d: the retry gave %v, %v", round, again, err)
		}
		for _, workload := range k.stack(name).GetWorkloads() {
			if workload.GetGeneration() != 1 {
				t.Errorf("round %d: %s has generation %d", round, workload.GetName(), workload.GetGeneration())
			}
		}
	}
	t.Logf("%d applies were lost and %d were saved before the crash", lost, saved)
	if lost == 0 || saved == 0 {
		t.Log("the crashes hit only one side of the commit")
	}
	k.waitFor("the agent runs all stacks", func() bool {
		response, err := k.admin.workloads().List(t.Context(), connect.NewRequest(&pb.WorkloadServiceListRequest{}))
		if err != nil {
			return false
		}
		for _, workload := range response.Msg.GetWorkloads() {
			if workload.GetSummary() != pb.Summary_SUMMARY_RUNNING {
				return false
			}
		}
		return len(response.Msg.GetWorkloads()) == 60
	})
}

func (c *cluster) stack(name string) *pb.Stack {
	c.Helper()
	response, err := c.admin.stacks().Get(c.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: name}))
	if err != nil {
		c.Fatal(errors.Join(errors.New(name), err))
	}
	return response.Msg.GetStack()
}
