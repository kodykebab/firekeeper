package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
)

func TestInterruptedEnrollmentIsNotFresh(t *testing.T) {
	dir := t.TempDir()
	if got, err := EnrollmentFingerprint(dir); got != "" || err != nil {
		t.Fatalf("empty: %q %v", got, err)
	}
	key, err := identity.CreateKey(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EnrollmentFingerprint(dir); err == nil {
		t.Fatal("lost reply looked like a new node")
	}
	controller := remote.Controller{Addresses: []string{"127.0.0.1:7443"}, PublicKey: key.Public()}
	if err := controller.Save(filepath.Join(dir, controllerFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := EnrollmentFingerprint(dir); err == nil {
		t.Fatal("missing database looked complete")
	}
	if err := os.WriteFile(filepath.Join(dir, databaseFile), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := EnrollmentFingerprint(dir); err != nil || got != key.Public().Fingerprint() {
		t.Fatalf("saved: %q %v", got, err)
	}
	if err := os.Remove(filepath.Join(dir, keyFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := EnrollmentFingerprint(dir); err == nil {
		t.Fatal("missing agent key went unnoticed")
	}
}
