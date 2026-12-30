package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestRequiredGitHubChecks(t *testing.T) {
	var app newApp
	command := &cobra.Command{}
	app.register(command)
	if err := command.ParseFlags([]string{"--memory", "64Mi", "--github", "owner/shop", "--wait-workflow", "ci.yml", "--wait-workflow", "lint.yml", "--wait-status", "external", "--github-timeout", "30m"}); err != nil {
		t.Fatal(err)
	}
	if err := app.check("shop/web"); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(app.workload())
	if err != nil || !strings.Contains(string(data), `"wait_for":{"statuses":["external"],"timeout":"30m","workflows":["ci.yml","lint.yml"]}`) {
		t.Fatalf("manifest %s, %v", data, err)
	}
	app.repository = ""
	if app.check("shop/web") == nil {
		t.Error("accepted checks without a repository")
	}
	app.workflows, app.statuses = nil, nil
	if app.check("shop/web") == nil {
		t.Error("accepted a timeout without checks")
	}
	output := captureOutput(t, func() { showCommit(&pb.Commit{WaitingFor: "ci.yml (missing)", WaitUntil: timestamppb.Now()}) })
	if !strings.Contains(output, "ci.yml (missing)") || !strings.Contains(output, "Wait until") || strings.Contains(output, "deployed") {
		t.Error(output)
	}
}
