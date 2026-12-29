package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func backupTargetCommand() *cobra.Command {
	command := &cobra.Command{Use: "target", Short: "Manage the places for backups"}
	command.AddCommand(backupTargetListCommand(), backupTargetSetCommand(), backupTargetRemoveCommand())
	return command
}

func backupTargetListCommand() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List the backup targets", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.backups.ListBackupTargets, &pb.ListBackupTargetsRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				rows := [][]string{{"TARGET", "PLACE", "STACKS"}}
				for _, target := range response.GetTargets() {
					rows = append(rows, []string{target.GetName(), targetPlace(target), orDash(strings.Join(target.GetStacks(), ", "))})
				}
				table(rows...)
			})
		}),
	}
}

func targetPlace(target *pb.BackupTarget) string {
	switch place := target.GetPlace().(type) {
	case *pb.BackupTarget_Directory:
		return place.Directory.GetDirectory() + " on " + place.Directory.GetNode()
	case *pb.BackupTarget_S3:
		return "S3 " + place.S3.GetEndpoint() + "/" + place.S3.GetBucket() + "/" + place.S3.GetPrefix()
	case *pb.BackupTarget_Sftp:
		return fmt.Sprintf("SFTP %s@%s:%d %s", place.Sftp.GetUser(), place.Sftp.GetHost(), place.Sftp.GetPort(), place.Sftp.GetDirectory())
	}
	return "unknown to this version of fk"
}

func backupTargetSetCommand() *cobra.Command {
	command := &cobra.Command{Use: "set", Short: "Add a target or change it"}
	command.AddCommand(setDirectoryTargetCommand(), setS3TargetCommand(), setSFTPTargetCommand())
	return command
}

func (c *client) setTarget(command *cobra.Command, target *pb.BackupTarget) error {
	if _, err := change(command.Context(), c, c.backups.SetBackupTarget, &pb.SetBackupTargetRequest{Target: target}); err != nil {
		return err
	}
	fmt.Printf("Saved. A stack uses it with this line in its manifest:\nbackup: { target: %s }\n", target.GetName())
	return nil
}

func setDirectoryTargetCommand() *cobra.Command {
	target := &pb.DirectoryTarget{}
	command := &cobra.Command{
		Use: "directory NAME --node NODE --directory DIRECTORY --filesystem UUID", Short: "Use a directory on a node, such as a USB disk", Args: arguments(1, 1),
		Long: "Use a directory on a node. On that node, run `sudo firekeeper-agent backup-target create DIRECTORY`. It creates the directory and prints this command with the UUID.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			return c.setTarget(command, &pb.BackupTarget{Name: given[0], Place: &pb.BackupTarget_Directory{Directory: target}})
		}),
	}
	command.Flags().StringVar(&target.Node, "node", "", "node that keeps the backups")
	command.Flags().StringVar(&target.Directory, "directory", "", "directory on that node")
	command.Flags().StringVar(&target.FilesystemUuid, "filesystem", "", "UUID of its filesystem")
	return command
}

func setS3TargetCommand() *cobra.Command {
	target := &pb.S3Target{}
	command := &cobra.Command{
		Use: "s3 NAME --endpoint HOST --bucket BUCKET --access-key KEY", Short: "Use a bucket. The secret key comes from standard input", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			secret, err := readSecret(command.Context(), "Secret key, empty keeps the saved one: ")
			if err != nil {
				return err
			}
			target.SecretKey = string(secret)
			return c.setTarget(command, &pb.BackupTarget{Name: given[0], Place: &pb.BackupTarget_S3{S3: target}})
		}),
	}
	command.Flags().StringVar(&target.Endpoint, "endpoint", "", "host with an optional port. http:// in front turns TLS off")
	command.Flags().StringVar(&target.Bucket, "bucket", "", "existing bucket")
	command.Flags().StringVar(&target.Prefix, "prefix", "", "start of each name in the bucket, such as home/")
	command.Flags().StringVar(&target.Region, "region", "", "region of the bucket")
	command.Flags().StringVar(&target.AccessKey, "access-key", "", "ID of the access key")
	return command
}

func setSFTPTargetCommand() *cobra.Command {
	target := &pb.SftpTarget{}
	var keyPath string
	command := &cobra.Command{
		Use: "sftp NAME --host HOST --user USER --directory DIRECTORY --host-key KEY --key FILE", Short: "Use a directory on an SSH server", Args: arguments(1, 1),
		Long: "Use a directory on an SSH server. Make a key for this purpose alone, because the nodes with the stacks get it: ssh-keygen -t ed25519 -N '' -f backup-key\n\n" +
			"`ssh-keyscan -t ed25519 HOST` prints the host key. Compare it with /etc/ssh/ssh_host_ed25519_key.pub on the server.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if keyPath != "" {
				key, err := os.ReadFile(keyPath)
				if err != nil {
					return exitError{exitUsage, err}
				}
				target.PrivateKey = string(key)
			}
			return c.setTarget(command, &pb.BackupTarget{Name: given[0], Place: &pb.BackupTarget_Sftp{Sftp: target}})
		}),
	}
	command.Flags().StringVar(&target.Host, "host", "", "name or address of the server")
	command.Flags().Uint32Var(&target.Port, "port", 22, "port of the server")
	command.Flags().StringVar(&target.User, "user", "", "user on the server")
	command.Flags().StringVar(&target.Directory, "directory", "", "existing directory on the server")
	command.Flags().StringVar(&target.HostKey, "host-key", "", "public key of the server, such as \"ssh-ed25519 AAAA...\"")
	command.Flags().StringVar(&keyPath, "key", "", "file with the private key. Without it, the saved key stays")
	return command
}

func backupTargetRemoveCommand() *cobra.Command {
	var yes bool
	command := &cobra.Command{
		Use: "rm NAME", Short: "Forget a target and the keys of its backups", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			response, err := read(command.Context(), c.backups.ListBackupTargets, &pb.ListBackupTargetsRequest{})
			if err != nil {
				return err
			}
			request := &pb.RemoveBackupTargetRequest{Name: given[0]}
			for _, target := range response.GetTargets() {
				if target.GetName() == given[0] {
					request.Repositories = target.GetRepositories()
				}
			}
			if request.GetRepositories() > 0 {
				question := fmt.Sprintf("Firekeeper forgets the keys of the backups of %d stacks there. Nobody can read them any more. Continue?", request.GetRepositories())
				if err := confirm(command.Context(), question, yes); err != nil {
					return err
				}
			}
			_, err = change(command.Context(), c, c.backups.RemoveBackupTarget, request)
			return err
		}),
	}
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	return command
}
