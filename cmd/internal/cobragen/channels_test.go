package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestGenerationSeparatesPreviewFields(t *testing.T) {
	apiDir := filepath.Join(t.TempDir(), "api")
	if err := os.MkdirAll(apiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"api.json", "mapping.yaml", "help.json"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "ags", "v20250920", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(apiDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	patch := `[{"op":"add","path":"/objects/StartSandboxInstanceRequest/members/-","value":{"name":"PreviewProbe","type":"string","member":"string","required":false}}]`
	for name, content := range map[string]string{"api.patch.json": patch, "mapping.patch.json": "[]", "help.patch.json": "[]"} {
		if err := os.WriteFile(filepath.Join(apiDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(t.TempDir())
	if err := run(apiDir, false); err != nil {
		t.Fatal(err)
	}
	stable, err := os.ReadFile("internal/apimeta/generated_model.go")
	if err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile("internal/apimeta/generated_model_stable.go")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stable, []byte("PreviewProbe")) || bytes.Contains(index, []byte("PreviewProbe")) {
		t.Fatal("preview field leaked into stable catalog")
	}
	preview, err := os.ReadFile("internal/apimeta/generated_model_preview.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(preview, []byte("PreviewProbe")) {
		t.Fatal("preview catalog omitted preview field")
	}
	sharedHelp := []byte("List purchased GPU resource groups")
	if !bytes.Contains(stable, sharedHelp) || bytes.Contains(index, sharedHelp) || bytes.Contains(preview, sharedHelp) {
		t.Fatal("unchanged help should occur only in the shared table")
	}
	if err := run(apiDir, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(apiDir, "api.patch.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(apiDir, true); err == nil {
		t.Fatal("check accepted stale preview outputs")
	}
	if err := run(apiDir, false); err != nil {
		t.Fatal(err)
	}
	for _, channel := range []string{"stable", "preview"} {
		data, err := os.ReadFile("internal/apimeta/generated_model_" + channel + ".go")
		if err != nil || !bytes.Contains(data, []byte("var "+channel+"Catalog = Catalog{")) || bytes.Contains(data, []byte("go:build")) || bytes.Contains(data, []byte("PreviewProbe")) {
			t.Fatalf("missing or stale %s index: %v", channel, err)
		}
	}
	stable, err = os.ReadFile("internal/apimeta/generated_model.go")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stable, []byte("go:build")) {
		t.Fatal("shared catalog retained channel constraint")
	}
}

func TestObsoleteOutputsMatchesNativePathsToSlashKeys(t *testing.T) {
	t.Chdir(t.TempDir())
	const key = "internal/apimeta/generated_model.go"
	// WalkDir returns backslashes on Windows, but renderTables always uses slashes.
	path := filepath.FromSlash(key)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	data := []byte(generatedMarker)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	obsolete, err := obsoleteOutputs(map[string][]byte{key: data})
	if err != nil {
		t.Fatal(err)
	}
	if len(obsolete) != 0 {
		t.Fatalf("expected generated file marked obsolete: %v", obsolete)
	}
}

func TestGeneratorNeverDeletesUnmarkedFile(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("internal/commands/fixture", 0755); err != nil {
		t.Fatal(err)
	}
	path := "internal/commands/fixture/api_preview.generated.go"
	if err := os.WriteFile(path, []byte("package fixture\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := obsoleteOutputs(map[string][]byte{}); err == nil {
		t.Fatal("unmarked file accepted for deletion")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

// The build-time metadata package lives below internal/apimeta, so the
// generated-model sweep must ignore its ordinary hand-written files.
func TestGeneratorIgnoresPatchSubpackage(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("internal/apimeta/patch", 0755); err != nil {
		t.Fatal(err)
	}
	path := "internal/apimeta/patch/generated_model.go"
	if err := os.WriteFile(path, []byte("package patch\n"), 0644); err != nil {
		t.Fatal(err)
	}
	obsolete, err := obsoleteOutputs(map[string][]byte{})
	if err != nil {
		t.Fatalf("patch subpackage rejected: %v", err)
	}
	if len(obsolete) != 0 {
		t.Fatalf("patch subpackage considered obsolete: %v", obsolete)
	}
}
