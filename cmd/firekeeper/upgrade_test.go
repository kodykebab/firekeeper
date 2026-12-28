package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestOlderVersion(t *testing.T) {
	for _, one := range []struct {
		a, b  string
		older bool
	}{
		{"0.2.0", "0.10.0", true}, {"0.10.0", "0.2.0", false}, {"0.2.0", "0.2.0", false}, {"1.0.0", "0.9.9", false},
		{"0.2.0-SNAPSHOT-aaa", "0.2.0-SNAPSHOT-bbb", false}, {"0.2.0", "development", false}, {"0.2.0", "", false},
	} {
		if olderVersion(one.a, one.b) != one.older {
			t.Errorf("%q before %q is not %v", one.a, one.b, one.older)
		}
	}
}

func TestParseFacts(t *testing.T) {
	facts := parseFacts("machine aarch64\naddress 127.0.0.1/8\naddress 192.0.2.10/24\naddress fe80::1/64\naddress wrong\nfirekeeper-agent rpm\n")
	if facts.architecture != "arm64" || !slices.Contains(facts.addresses, "192.0.2.10") || len(facts.addresses) != 3 || facts.packages["firekeeper-agent"] != "rpm" {
		t.Errorf("%+v", facts)
	}
}

// TestHostCommand runs the script through a fake ssh, which passes it to a shell as sshd does.
func TestHostCommand(t *testing.T) {
	directory := t.TempDir()
	fake := "#!/bin/sh\nwhile [ \"$1\" != -- ]; do shift; done\n[ \"$2\" = '-odd host' ] || exit 1\nexec sh -c \"$3\"\n"
	if err := os.WriteFile(filepath.Join(directory, "ssh"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	content := "it's\nbinary\x00 content $HOME"
	source, target := filepath.Join(directory, "source"), filepath.Join(directory, "it's a target")
	if err := os.WriteFile(source, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, to := range []host{{"-odd host"}, {}} {
		if err := to.copy(t.Context(), source, quoted(target)); err != nil {
			t.Fatal(err)
		}
		if copied, err := os.ReadFile(target); err != nil || string(copied) != content {
			t.Errorf("%s: %q, %v", to, copied, err)
		}
		if _, err := to.output(t.Context(), inspectTimeout, nil, "echo 'the cause' >&2; exit 3"); err == nil || !strings.Contains(err.Error(), "the cause") {
			t.Errorf("%s: %v", to, err)
		}
	}
	if _, err := (host{}).inspect(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestCompareAfterUpgrade(t *testing.T) {
	defer func(old string) { version = old }(version)
	version = "0.2.0"
	node := func(name, version string, connectivity pb.Connectivity) *pb.Node {
		return &pb.Node{Name: name, AgentVersion: version, Connectivity: connectivity}
	}
	workload := func(node string, summary pb.Summary, fresh bool, generation uint64) *pb.Workload {
		return &pb.Workload{Id: node, Node: node, Stack: "notes", Name: "web", Summary: summary, Fresh: fresh, Generation: generation}
	}
	const online, offline = pb.Connectivity_CONNECTIVITY_ONLINE, pb.Connectivity_CONNECTIVITY_UNREACHABLE
	const running, asleep, blocked = pb.Summary_SUMMARY_RUNNING, pb.Summary_SUMMARY_ASLEEP, pb.Summary_SUMMARY_BLOCKED
	u := upgrade{
		nodes:  []*pb.Node{node("arch", "0.1.0", online), node("attic", "0.1.0", offline)},
		before: []*pb.Workload{workload("arch", running, true, 1)},
	}
	for name, one := range map[string]struct {
		changed  string
		arch     *pb.Node
		workload *pb.Workload
		want     string
	}{
		"controller done":             {"", node("arch", "0.1.0", online), workload("arch", asleep, true, 1), ""},
		"controller lost a node":      {"", node("arch", "0.1.0", offline), workload("arch", running, true, 1), "not online"},
		"agent done":                  {"arch", node("arch", "0.2.0", online), workload("arch", running, true, 1), ""},
		"agent with the old version":  {"arch", node("arch", "0.1.0", online), workload("arch", running, true, 1), "did not connect with version"},
		"agent did not return":        {"arch", node("arch", "0.2.0", offline), workload("arch", running, true, 1), "not online"},
		"old observation":             {"arch", node("arch", "0.2.0", online), workload("arch", running, false, 1), "worked before"},
		"workload failed":             {"arch", node("arch", "0.2.0", online), workload("arch", blocked, true, 1), "worked before"},
		"somebody deployed meanwhile": {"arch", node("arch", "0.2.0", online), workload("arch", blocked, true, 2), ""},
	} {
		err := u.compare(one.changed, []*pb.Node{one.arch, node("attic", "0.1.0", offline)}, []*pb.Workload{one.workload})
		if one.want == "" && err != nil || one.want != "" && (err == nil || !strings.Contains(err.Error(), one.want)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
