package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func workflowText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatalf("read workflow: %v", err)
	}
	return string(data)
}

func TestSandboxImageEmbedsModuleGoToolchain(t *testing.T) {
	containerfile := workflowText(t, "infra/sandbox.Containerfile")
	mod := workflowText(t, "go.mod")
	// The module directive is the source of truth for the sandbox toolchain.
	for _, line := range strings.Split(mod, "\n") {
		if version, ok := strings.CutPrefix(line, "go "); ok {
			if !strings.Contains(containerfile, "\nARG GO_VERSION="+version+"\n") {
				t.Fatalf("sandbox image must embed Go %s as declared by go.mod", version)
			}
			return
		}
	}
	t.Fatal("go.mod is missing its Go version directive")
}

func TestSandboxImageWorkflowPublishesReleaseTaggedPackage(t *testing.T) {
	text := workflowText(t, ".github/workflows/sandbox-image.yml")
	for _, want := range []string{
		"tags: ['v*']",
		"GITHUB_REF_NAME",
		"${IMAGE_NAME}:${TAG_NAME}",
		"podman pull \"${IMAGE_NAME}:latest\"",
		"scripts/smoke/sandbox-image.sh",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("sandbox image workflow missing %q", want)
		}
	}
}

func TestDocumentsImageWorkflowTracksHelpersAndVerifiesPull(t *testing.T) {
	text := workflowText(t, ".github/workflows/documents-image.yml")
	for _, want := range []string{
		"tags: ['v*']",
		"internal/documents/pyhelpers/**",
		"GITHUB_REF_NAME",
		"${IMAGE_NAME}:${TAG_NAME}",
		"podman pull \"${IMAGE_NAME}:latest\"",
		"scripts/smoke/documents-image.sh",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("documents image workflow missing %q", want)
		}
	}
}
