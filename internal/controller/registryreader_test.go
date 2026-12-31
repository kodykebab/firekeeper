package controller

import (
	"os"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/controller/store"
)

func TestRegistryScope(t *testing.T) {
	for _, invalid := range []string{"web:latest", "localhost:3000/web:1", "registry.example.com/web:1", "web:2.0-rc2", "web:1.0.0-beta", "web:01.3"} {
		if _, err := publicRegistry(invalid); err == nil {
			t.Error(invalid)
		}
	}
}

func TestRegistryPublic(t *testing.T) {
	if os.Getenv("FIREKEEPER_TEST_REGISTRY") == "" {
		t.Skip("set FIREKEEPER_TEST_REGISTRY to contact the public registries")
	}
	for _, image := range []string{"docker.io/henrygd/beszel:0.19.0", "ghcr.io/mealie-recipes/mealie:v3.1.0"} {
		t.Run(image, func(t *testing.T) {
			r, err := publicRegistry(image)
			if err != nil {
				t.Fatal(err)
			}
			result := store.ImageCheck{Current: image, Architecture: "arm64"}
			if err := r.check(t.Context(), &result); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(result.Candidate, "@sha256:") {
				t.Fatal(result)
			}
			t.Log(result.Candidate)
		})
	}
}
