package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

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
)

// Configuration is the content of controller.yaml.
type Configuration struct {
	Directory string   `yaml:"directory"`
	Listen    []string `yaml:"listen"`
	// Addresses are the addresses in invitations. The default is Listen.
	Addresses []string `yaml:"addresses,omitempty"`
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

// Initialize creates the authority and its first admin device. It returns the controller key.
// The database gets its final name last, so an interrupted run can start again.
func Initialize(directory, deviceName string, device identity.PublicKey) (identity.PublicKey, error) {
	final := filepath.Join(directory, databaseFile)
	if _, err := os.Stat(final); err == nil {
		return nil, fmt.Errorf("%w: %s", ErrInitialized, directory)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, err
	}
	temporary := final + ".new"
	for _, name := range []string{keyFile, secretKeyFile, databaseFile + ".new", databaseFile + ".new-wal", databaseFile + ".new-shm"} {
		if err := os.Remove(filepath.Join(directory, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	key, err := identity.CreateKey(filepath.Join(directory, keyFile))
	if err != nil {
		return nil, err
	}
	if err := createSecretKey(filepath.Join(directory, secretKeyFile)); err != nil {
		return nil, err
	}
	database, err := store.Create(temporary, model.Authority{ID: uuid.NewString(), Epoch: 1})
	if err != nil {
		return nil, err
	}
	err = database.Write(context.Background(), actorController, func(tx *store.Tx) error {
		_, err := tx.AddDevice(deviceName, device, true, store.Grant{Role: store.RoleAdmin})
		return err
	})
	if err := errors.Join(err, database.Close()); err != nil {
		return nil, err
	}
	return key.Public(), os.Rename(temporary, final)
}
