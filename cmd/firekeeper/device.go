package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/skip2/go-qrcode"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func parseRole(text string) (pb.Role, error) {
	role := pb.Role(pb.Role_value["ROLE_"+strings.ToUpper(text)])
	if role == pb.Role_ROLE_UNSPECIFIED {
		return role, usageError("the role must be viewer, operator or admin")
	}
	return role, nil
}

func deviceCommand() *cobra.Command {
	command := &cobra.Command{Use: "device", Short: "Manage the devices that may use this cluster"}
	command.AddCommand(deviceInviteCommand(), deviceJoinCommand(), deviceListCommand(), deviceApproveCommand(), deviceRevokeCommand())
	return command
}

func deviceInviteCommand() *cobra.Command {
	var role string
	var trusted bool
	command := &cobra.Command{
		Use: "invite", Short: "Invite a new device or a browser", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			wanted, err := parseRole(role)
			if err != nil {
				return err
			}
			response, err := change(command.Context(), c, c.identities.InviteDevice, &pb.InviteDeviceRequest{Role: wanted, WithoutApproval: trusted})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				fmt.Printf("Run this on the new device before %s:\n\n  fk device join %s\n", localTime(response.GetExpiresAt()), response.GetToken())
				printLink(response.GetLink())
			})
		}),
	}
	command.Flags().StringVar(&role, "role", "viewer", "viewer, operator or admin")
	command.Flags().BoolVar(&trusted, "without-approval", false, "let the device connect without a check of its fingerprint")
	return command
}

// printLink shows the invitation for a browser. A phone reads the code with its camera.
func printLink(link string) {
	if link == "" {
		return
	}
	fmt.Printf("\nFor a phone or a browser in your Tailscale network, open this link instead:\n\n  %s\n", link)
	if code, err := qrcode.New(link, qrcode.Medium); err == nil && term.IsTerminal(int(os.Stdout.Fd())) {
		fmt.Println()
		for line := range strings.Lines(code.ToSmallString(false)) {
			fmt.Printf("\x1b[97;40m%s\x1b[0m\n", strings.TrimSpace(line)) // white on black in every color theme
		}
	}
}

func deviceJoinCommand() *cobra.Command {
	return &cobra.Command{
		Use: "join TOKEN", Short: "Connect this device to a controller", Args: arguments(1, 1),
		RunE: func(command *cobra.Command, given []string) error {
			name, err := os.Hostname()
			if err != nil {
				return err
			}
			fingerprint, approved, err := enrollDevice(command.Context(), given[0], name)
			if err != nil {
				return err
			}
			fmt.Println("This device is enrolled. Its fingerprint is", fingerprint)
			if !approved {
				fmt.Println("An admin must now approve it with: fk device approve")
			}
			return nil
		},
	}
}

func deviceListCommand() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List devices", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.identities.List, &pb.IdentityServiceListRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				rows := [][]string{{"DEVICE", "NAME", "STATE", "ROLES", "FINGERPRINT"}}
				for _, device := range response.GetDevices() {
					state := mark(good, "approved")
					if !device.GetApproved() {
						state = mark(warning, "waits for approval")
					}
					var roles []string
					for _, grant := range device.GetGrants() {
						roles = append(roles, strings.TrimSpace(word(grant.GetRole(), "ROLE_")+" "+grant.GetNode()+grant.GetStack()))
					}
					rows = append(rows, []string{device.GetId(), device.GetName(), state, strings.Join(roles, ", "), device.GetFingerprint()})
				}
				table(rows...)
			})
		}),
	}
}

func deviceApproveCommand() *cobra.Command {
	return &cobra.Command{
		Use: "approve ID FINGERPRINT", Short: "Let a device connect after you compared its fingerprint", Args: arguments(2, 2),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			_, err := change(command.Context(), c, c.identities.Approve, &pb.IdentityServiceApproveRequest{Id: given[0], Fingerprint: given[1]})
			return err
		}),
	}
}

func deviceRevokeCommand() *cobra.Command {
	return &cobra.Command{
		Use: "revoke ID", Short: "Take all rights from a device", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			_, err := change(command.Context(), c, c.identities.Revoke, &pb.RevokeRequest{Id: given[0]})
			return err
		}),
	}
}

// scopedRole reads the arguments DEVICE ROLE and the flags for the scope.
type scopedRole struct{ node, stack string }

func (s *scopedRole) register(command *cobra.Command) {
	command.Flags().StringVar(&s.node, "node", "", "only for this node")
	command.Flags().StringVar(&s.stack, "stack", "", "only for this stack")
}

func (s *scopedRole) entry(role string) (*pb.GrantEntry, error) {
	wanted, err := parseRole(role)
	return &pb.GrantEntry{Role: wanted, Node: s.node, Stack: s.stack}, err
}

func grantCommand() *cobra.Command {
	var scope scopedRole
	command := &cobra.Command{
		Use: "grant DEVICE ROLE", Short: "Give a role to a device", Args: arguments(2, 2),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			entry, err := scope.entry(given[1])
			if err != nil {
				return err
			}
			_, err = change(command.Context(), c, c.identities.Grant, &pb.GrantRequest{DeviceId: given[0], Grant: entry})
			return err
		}),
	}
	scope.register(command)
	return command
}

func revokeGrantCommand() *cobra.Command {
	var scope scopedRole
	command := &cobra.Command{
		Use: "revoke-grant DEVICE ROLE", Short: "Take a role from a device", Args: arguments(2, 2),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			entry, err := scope.entry(given[1])
			if err != nil {
				return err
			}
			_, err = change(command.Context(), c, c.identities.RevokeGrant, &pb.RevokeGrantRequest{DeviceId: given[0], Grant: entry})
			return err
		}),
	}
	scope.register(command)
	return command
}
