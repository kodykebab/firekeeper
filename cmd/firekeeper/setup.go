package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/remote"
)

func setupCommand() *cobra.Command {
	return &cobra.Command{Use: "setup", Short: "Set up this host interactively", Args: arguments(0, 0), RunE: func(cmd *cobra.Command, _ []string) error {
		if !term.IsTerminal(int(os.Stdin.Fd())) || !isTerminal || !canAsk() {
			return usageError("open an interactive terminal and run fk setup")
		}
		if os.Geteuid() == 0 || os.Getenv("FIREKEEPER_HOME") != "" {
			return usageError("run fk setup from your regular account with the default Firekeeper home")
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Minute)
		defer cancel()
		fmt.Println(paint(strong, "Firekeeper setup") + "  " + version)
		h, err := localSetup(ctx)
		if err != nil {
			return err
		}
		if err := h.plan(ctx); err != nil {
			return err
		}
		if !h.controller && !h.agent {
			fmt.Println("The CLI is installed. Use fk device invite on the controller, then fk device join on this computer.")
			return nil
		}
		if h.controller && !installed(controllerConfig) {
			path, err := home()
			if err != nil {
				return err
			}
			if installed(filepath.Join(path, controllerFile)) || installed("/var/lib/firekeeper-controller") {
				return errors.New("found a device or controller without controller.yaml. Check the existing installation before initializing")
			}
		}
		if err := h.install(ctx); err != nil {
			return err
		}
		actual, err := localSetup(ctx)
		if err != nil {
			return err
		}
		if actual.agent != h.agent || actual.controller != h.controller {
			return errors.New("installed services differ from the setup plan. Check the package manager before continuing")
		}
		var c *client
		if h.controller {
			if !installed(controllerConfig) {
				if err := confirm(ctx, "Create a controller and make this account its first admin?", false); err != nil {
					return err
				}
				if err := privileged(ctx, "/usr/bin/fk", "init"); err != nil {
					return err
				}
			}
			if err := startService(ctx, controllerProgram); err != nil {
				return err
			}
			c, err = localController()
			if err != nil {
				return err
			}
			if err := waitUntil(ctx, func() error { return c.checkController(ctx) }); err != nil {
				return err
			}
			fmt.Println("Controller connected.")
		}
		if h.agent {
			if err := h.setupAgent(ctx, c); err != nil {
				return err
			}
		}
		if c != nil {
			fmt.Println("Run fk for the dashboard, fk ui for the web interface or fk app list for the catalog.")
		}
		return nil
	}}
}

func startService(ctx context.Context, name string) error {
	if serviceActive(ctx, name) {
		return nil
	}
	if err := confirm(ctx, "Enable and start "+name+"?", false); err != nil {
		return err
	}
	return privileged(ctx, "systemctl", "enable", "--now", name)
}

func (h setupHost) setupAgent(ctx context.Context, c *client) error {
	if !installed(agentConfig) {
		if err := confirm(ctx, "Prepare the agent for "+h.runtime+"?", false); err != nil {
			return err
		}
		if h.runtime == "docker" && !installed("/run/docker.sock") {
			if err := privileged(ctx, "systemctl", "enable", "--now", "docker"); err != nil {
				return err
			}
		}
		if err := privileged(ctx, "/usr/bin/firekeeper-agent-setup", h.runtime); err != nil {
			return err
		}
	}
	fingerprint, err := agentCheck(ctx)
	if err != nil {
		return err
	}
	fresh := fingerprint == "unenrolled"
	if fresh {
		if serviceActive(ctx, agentProgram) {
			return errors.New("agent already running. Check its configuration")
		}
		if err := enrollLocal(ctx, c); err != nil {
			return err
		}
		fingerprint, err = agentCheck(ctx)
		if err != nil {
			return err
		}
		if fingerprint == "unenrolled" {
			return errors.New("agent enrollment did not finish")
		}
	}
	if c == nil {
		fmt.Println("Agent fingerprint:", fingerprint)
		fmt.Println("On the controller, compare it with fk node list and run fk node approve NODE FINGERPRINT.")
		if err := startService(ctx, agentProgram); err != nil {
			return err
		}
		fmt.Println("Check fk node list on the controller to confirm this agent is online.")
		return nil
	}
	node, err := c.localNode(ctx, fingerprint)
	if err != nil {
		return err
	}
	if !node.GetApproved() {
		fmt.Printf("Local agent: %s\nController:  %s (%s)\n", fingerprint, node.GetFingerprint(), node.GetName())
		if err := confirm(ctx, "Do the fingerprints match? Approve this node?", false); err != nil {
			return err
		}
		if _, err := change(ctx, c, c.nodes.Approve, &pb.NodeServiceApproveRequest{Id: node.GetId(), Fingerprint: fingerprint}); err != nil {
			return err
		}
	}
	if err := startService(ctx, agentProgram); err != nil {
		return err
	}
	if err := waitUntil(ctx, func() error { return c.checkNode(ctx, fingerprint) }); err != nil {
		return fmt.Errorf("%w. Run fk doctor", err)
	}
	fmt.Printf("Node %s is online and ready.\n", node.GetName())
	if fresh {
		return c.offerExample(ctx, node.GetName())
	}
	return nil
}

// localController uses only the local listener, even when the device also knows remote addresses.
func localController() (*client, error) {
	path, err := home()
	if err != nil {
		return nil, err
	}
	saved, err := remote.Load(filepath.Join(path, controllerFile))
	if err != nil {
		return nil, fmt.Errorf("use the account that initialized this controller: %w", err)
	}
	saved.Addresses = []string{"127.0.0.1:7443"}
	saved.TailnetAddresses = nil
	return deviceClient(path, saved)
}

var setupNodeName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func enrollLocal(ctx context.Context, c *client) error {
	var token string
	if c == nil {
		fmt.Println("Run fk node invite NAME on the controller. Paste only the invitation token here.")
		secret, err := readSecret(ctx, "Invitation: ")
		if err != nil {
			return err
		}
		token = string(secret)
	} else {
		name, err := setupLine(ctx, "Node name [homelab]: ")
		if err != nil {
			return err
		}
		if name == "" {
			name = "homelab"
		}
		if !setupNodeName.MatchString(name) {
			return usageError("use a node name of up to 63 lowercase letters, digits and internal hyphens")
		}
		nodes, err := read(ctx, c.nodes.List, &pb.NodeServiceListRequest{})
		if err != nil {
			return err
		}
		for _, node := range nodes.GetNodes() {
			if node.GetName() == name {
				return fmt.Errorf("a node named %s already exists. Compare fingerprints with fk node list before continuing", name)
			}
		}
		if err := confirm(ctx, "Enroll this host as "+name+"?", false); err != nil {
			return err
		}
		invite, err := change(ctx, c, c.nodes.Invite, &pb.NodeServiceInviteRequest{Name: name})
		if err != nil {
			return err
		}
		token = invite.GetToken()
	}
	return localCommand(ctx, installTimeout, strings.NewReader(token), os.Stdout, "sudo", "-u", "firekeeper", "/usr/bin/firekeeper-agent", "enroll", "-")
}

func (c *client) offerExample(ctx context.Context, node string) error {
	yes, err := ask(ctx, "Deploy the hello sample on localhost:8080?")
	if err != nil || !yes {
		return err
	}
	manifest := fmt.Sprintf(`apiVersion: firekeeper/v1
kind: Stack
name: hello
node: %q
workloads:
  web:
    container:
      image: docker.io/library/nginx:1.29-alpine
      memory: 64Mi
      ports: [{container: 80, host: 8080}]
    health: {http: {port: 80, path: /}}
`, node)
	plan, err := read(ctx, c.stacks.Plan, &pb.PlanRequest{Manifest: manifest})
	if err != nil {
		return err
	}
	if len(plan.Stacks) != 1 || plan.Stacks[0].GetRevision() != 0 {
		return errors.New("a hello stack already exists. Leaving it unchanged")
	}
	printPlan(plan)
	jobs, err := c.save(ctx, plan, manifest, false)
	if err != nil {
		return err
	}
	if err := c.finish(ctx, jobs, waitOptions{wait: true, timeout: 5 * time.Minute}); err != nil {
		return err
	}
	fmt.Println("Try curl http://localhost:8080 on this host. Remove the sample with fk rm hello.")
	return nil
}
