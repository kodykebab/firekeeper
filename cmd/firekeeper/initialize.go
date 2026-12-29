package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	encryption "filippo.io/age"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/kodykebab/firekeeper/internal/controller"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/transport"
)

// confirmedLetters is how much of the recovery key the user types again.
const confirmedLetters = 6

// installation creates the files of a controller on this host.
type installation struct {
	configuration controller.Configuration
	path          string
}

func (i *installation) addFlags(command *cobra.Command) {
	command.Flags().StringVar(&i.path, "config", "/etc/firekeeper/controller.yaml", "configuration file to write")
	command.Flags().StringVar(&i.configuration.Directory, "directory", "/var/lib/firekeeper-controller", "state directory")
	command.Flags().StringSliceVar(&i.configuration.Listen, "listen", nil, "addresses with ports (default: the LAN address and localhost, port 7443)")
}

func initCommand() *cobra.Command {
	var target installation
	var recipient string
	command := &cobra.Command{
		Use: "init", Short: "Create a new controller on this host", Args: arguments(0, 0),
		RunE: func(command *cobra.Command, _ []string) error {
			return target.install(func(device controller.Device) (identity.PublicKey, error) {
				if device.Controller != nil {
					return nil, errKnownController
				}
				recovery, err := recoveryRecipient(command.Context(), recipient)
				if err != nil {
					return nil, err
				}
				return controller.Initialize(target.configuration.Directory, recovery, device)
			})
		},
	}
	target.addFlags(command)
	command.Flags().StringVar(&recipient, "recovery-recipient", "", "public part of an existing age key, instead of a new recovery key")
	return command
}

func controllerCommand() *cobra.Command {
	command := &cobra.Command{Use: "controller", Short: "Restore or follow a controller"}
	var target installation
	restore := &cobra.Command{
		Use: "restore FILE", Short: "Continue a lost controller on this host from a snapshot", Args: arguments(1, 1),
		RunE: func(command *cobra.Command, given []string) error { return target.restore(command.Context(), given[0]) },
	}
	target.addFlags(restore)
	command.AddCommand(restore, &cobra.Command{
		Use: "address ADDRESS...", Short: "Follow a controller that moved. Its key must be the same", Args: arguments(1, 10),
		RunE: func(_ *cobra.Command, given []string) error {
			path, err := home()
			if err != nil {
				return err
			}
			file := filepath.Join(path, controllerFile)
			saved, err := remote.Load(file)
			if err != nil {
				return err
			}
			saved.Addresses = given
			return saved.Save(file)
		},
	})
	return command
}

// install creates the controller and then the files that point to it.
func (i *installation) install(create func(controller.Device) (identity.PublicKey, error)) (err error) {
	if len(i.configuration.Listen) == 0 {
		address, err := transport.LANAddress()
		if err != nil {
			return err
		}
		i.configuration.Listen = []string{address + ":7443", "127.0.0.1:7443"}
		i.configuration.Addresses = i.configuration.Listen[:1]
	}
	if _, err := os.Stat(i.path); !errors.Is(err, os.ErrNotExist) {
		return usageError("%s already exists", i.path)
	}
	home, key, known, err := deviceKey()
	if err != nil {
		return err
	}
	// The directory of a person must not stay with root after an error.
	defer func() { err = errors.Join(err, giveToInvoker(home)) }()
	name, err := os.Hostname()
	if err != nil {
		return err
	}
	public, err := create(controller.Device{Name: name, Key: key.Public(), Controller: known})
	if err != nil {
		return err
	}
	if err := i.configuration.Save(i.path); err != nil {
		return err
	}
	saved := remote.Controller{Addresses: i.configuration.Listen, PublicKey: public}
	if err := saved.Save(filepath.Join(home, controllerFile)); err != nil {
		return err
	}
	fmt.Println("The controller is ready. Its fingerprint is", public.Fingerprint())
	fmt.Println("Start it with:        sudo systemctl enable --now firekeeper-controller")
	fmt.Println("Or without a package: firekeeper-controller -config", i.path)
	return nil
}

func (i *installation) restore(ctx context.Context, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	text, err := readSecret(ctx, "Recovery key: ")
	if err != nil {
		return err
	}
	recovery, err := encryption.ParseX25519Identity(strings.ToUpper(strings.TrimSpace(string(text))))
	if err != nil {
		return usageError("this is not a recovery key. It starts with AGE-SECRET-KEY-1")
	}
	var restored controller.Restored
	err = i.install(func(device controller.Device) (identity.PublicKey, error) {
		restored, err = controller.Restore(i.configuration.Directory, file, recovery, device)
		return restored.Key, err
	})
	if err != nil {
		return err
	}
	fmt.Println("\nIt continues from", restored.SnapshotAt.Local().Format(time.RFC1123)+". Later changes are lost.")
	fmt.Println("Keep the old controller off. It was at", strings.Join(restored.Addresses, ", "))
	fmt.Println("On a node that does not connect:   sudo -u firekeeper firekeeper-agent set-controller", i.configuration.Listen[0])
	fmt.Println("On your other devices:             fk controller address", i.configuration.Listen[0])
	fmt.Println("When a node shows RECOVERY_HOLD:   fk node recover NODE")
	return nil
}

// recoveryRecipient returns the public recovery key. It shows a new private key once.
func recoveryRecipient(ctx context.Context, given string) (*encryption.X25519Recipient, error) {
	if given != "" {
		recipient, err := encryption.ParseX25519Recipient(given)
		if err != nil {
			return nil, usageError("the recovery key must be an X25519 key. A newer age creates one with: age-keygen -pq=false")
		}
		return recipient, nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil, usageError("the recovery key needs a terminal. Use --recovery-recipient in a script")
	}
	key, err := encryption.GenerateX25519Identity()
	if err != nil {
		return nil, err
	}
	text := key.String()
	fmt.Printf("This is your recovery key. It is shown only once:\n\n  %s\n\n", text)
	fmt.Println("Write it down and keep it away from this host. Without it, nobody can restore a lost controller.")
	input := bufio.NewReader(os.Stdin)
	for {
		fmt.Printf("Type the last %d letters of the key: ", confirmedLetters)
		line, err := interruptible(ctx, func() (string, error) { return input.ReadString('\n') })
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(strings.TrimSpace(line), text[len(text)-confirmedLetters:]) {
			return key.Recipient(), nil
		}
		fmt.Println("That does not match.")
	}
}
