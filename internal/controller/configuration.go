package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	keyFile       = "controller.key"
	secretKeyFile = "secrets.key"
	databaseFile  = "firekeeper.db"
	// TailnetDirectory holds the keys of the controller in the tailnet, inside the state directory. No snapshot has them.
	TailnetDirectory = "tailnet"
)

// Configuration is the content of controller.yaml.
type Configuration struct {
	Directory string   `yaml:"directory"`
	Listen    []string `yaml:"listen"`
	// Addresses are the addresses in invitations. The default is Listen.
	Addresses []string `yaml:"addresses,omitempty"`
	// Shell is the old switch for shells. It counts until an admin uses the new one.
	Shell bool `yaml:"shell,omitempty"`
	// MessageDelay is how long a problem lasts before a message. Only tests change it.
	MessageDelay time.Duration `yaml:"-"`
	// ReplaceDelay is how long a node is silent before its stacks can start on another one. Only tests change it.
	ReplaceDelay time.Duration `yaml:"-"`
	// CatalogClient downloads the catalogs of others. Only tests change it.
	CatalogClient *http.Client `yaml:"-" json:"-"`
	// GitHub replaces the address of the API and the time between two looks at the commits. Only tests change it.
	GitHub GitHubAPI `yaml:"-"`
	// SleepTimes are the times around the sleep of a host. Only tests change them.
	SleepTimes *SleepTimes `yaml:"-"`
}

// LoadConfiguration reads the file and rejects unknown keys.
func LoadConfiguration(path string) (Configuration, error) {
	file, err := os.Open(path)
	if err != nil {
		return Configuration{}, err
	}
	defer file.Close()
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	var configuration Configuration
	if err := decoder.Decode(&configuration); err != nil {
		return Configuration{}, fmt.Errorf("%s: %w", path, err)
	}
	if configuration.Directory == "" || len(configuration.Listen) == 0 {
		return Configuration{}, fmt.Errorf("%s: directory and listen are required", path)
	}
	return configuration, nil
}

// Save writes the file for LoadConfiguration.
func (c Configuration) Save(path string) error {
	content, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0o644)
}

// ErrInitialized means that the directory already holds a controller.
var ErrInitialized = errors.New("the controller is already initialized")

// newDatabaseFile gets its final name last, so an interrupted run can start again.
const newDatabaseFile = databaseFile + ".new"

// prepare makes an empty state directory. It never touches an initialized one.
func prepare(directory string) error {
	if _, err := os.Stat(filepath.Join(directory, databaseFile)); err == nil {
		return fmt.Errorf("%w: %s", ErrInitialized, directory)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	for _, name := range []string{keyFile, secretKeyFile, recoveryFile, newDatabaseFile, newDatabaseFile + "-wal", newDatabaseFile + "-shm"} {
		if err := os.Remove(filepath.Join(directory, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Device is the computer that creates or restores a controller. It becomes an admin.
type Device struct {
	Name string
	Key  identity.PublicKey
	// Controller is the key of the controller that the device already uses, or nil.
	Controller identity.PublicKey
}

// Initialize creates the authority and its first admin device. It returns the controller key.
// The recovery key is public. Its private part opens the snapshots.
func Initialize(directory string, recovery *age.X25519Recipient, device Device) (identity.PublicKey, error) {
	if err := prepare(directory); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(directory, recoveryFile), []byte(recovery.String()+"\n"), 0o600); err != nil {
		return nil, err
	}
	key, err := identity.CreateKey(filepath.Join(directory, keyFile))
	if err != nil {
		return nil, err
	}
	if err := createSecretKey(filepath.Join(directory, secretKeyFile)); err != nil {
		return nil, err
	}
	database, err := store.Create(filepath.Join(directory, newDatabaseFile), model.Authority{ID: uuid.NewString(), Epoch: 1})
	if err != nil {
		return nil, err
	}
	err = database.Write(context.Background(), actorController, func(tx *store.Tx) error {
		_, err := tx.AddDevice(device.Name, device.Key, true, store.Grant{Role: store.RoleAdmin})
		return err
	})
	if err := errors.Join(err, database.Close()); err != nil {
		return nil, err
	}
	return key.Public(), os.Rename(filepath.Join(directory, newDatabaseFile), filepath.Join(directory, databaseFile))
}

// Restored describes a restored controller.
type Restored struct {
	Key identity.PublicKey
	// SnapshotAt is the time of the snapshot. Later changes are lost.
	SnapshotAt time.Time
	// Addresses are the addresses of the lost controller.
	Addresses []string
}

// Restore creates a controller from a snapshot, with a higher epoch.
func Restore(directory string, sealed io.Reader, recovery age.Identity, device Device) (Restored, error) {
	content, err := openSnapshot(sealed, recovery)
	if err != nil {
		return Restored{}, fmt.Errorf("open the snapshot: %w", err)
	}
	key, err := identity.ParseKey(content.Key)
	if err != nil {
		return Restored{}, fmt.Errorf("the key in the snapshot: %w", err)
	}
	if device.Controller != nil && !device.Controller.Equal(key.Public()) {
		return Restored{}, errors.New("this device belongs to another controller than the snapshot")
	}
	if err := prepare(directory); err != nil {
		return Restored{}, err
	}
	for name, file := range content.files(newDatabaseFile) {
		if err := os.WriteFile(filepath.Join(directory, name), *file, 0o600); err != nil {
			return Restored{}, err
		}
	}
	database, err := store.Open(filepath.Join(directory, newDatabaseFile))
	if err != nil {
		return Restored{}, err
	}
	err = database.Write(context.Background(), actorController, func(tx *store.Tx) error { return restoreAccess(tx, device, content.CreatedAt) })
	if err := errors.Join(err, database.Close()); err != nil {
		return Restored{}, err
	}
	restored := Restored{Key: key.Public(), SnapshotAt: content.CreatedAt, Addresses: content.Configuration.Listen}
	return restored, os.Rename(filepath.Join(directory, newDatabaseFile), filepath.Join(directory, databaseFile))
}

// restoreAccess raises the epoch and makes the device an admin. The only admin device may be
// lost together with the old controller.
func restoreAccess(tx *store.Tx, device Device, snapshotAt time.Time) error {
	if err := tx.RaiseEpoch(); err != nil {
		return err
	}
	admin := store.Grant{Role: store.RoleAdmin}
	known, err := tx.DeviceByKey(device.Key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		_, err = tx.AddDevice(device.Name, device.Key, true, admin)
	case err == nil:
		err = errors.Join(tx.AddGrant(known.ID, admin), tx.ApproveDevice(known.ID, device.Key.Fingerprint()))
	}
	if err != nil {
		return err
	}
	return tx.AddEvent(store.Event{Kind: "controller.restored", Severity: store.SeverityWarning,
		Message: "the controller continues from the snapshot of " + snapshotAt.UTC().Format(time.RFC3339)})
}
