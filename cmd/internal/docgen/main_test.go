package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func TestDocgenChannels(t *testing.T) {
	// Generate in fresh processes so the global Cobra tree cannot leak across channels.
	binary := filepath.Join(t.TempDir(), "docgen")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %s %v", out, err)
	}
	var stable int
	testchannel.Both(t, func(t *testing.T) {
		pages := catalogPages(t)
		preview := apimeta.ActiveChannel() == apimeta.Preview
		if !preview {
			stable = len(pages)
		} else if len(pages) <= stable {
			t.Fatalf("preview=%d stable=%d", len(pages), stable)
		}
		for _, format := range []struct{ name, separator, ext string }{{"markdown", "_", ".md"}, {"man", "-", ".1"}} {
			dir := t.TempDir()
			cmd := exec.CommandContext(t.Context(), binary, format.name, "--dir", dir)
			cmd.Env = append(os.Environ(), testchannel.Env())
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %s %v", format.name, out, err)
			}
			t.Logf("%s", out)
			files, err := os.ReadDir(dir)
			if err != nil || len(files) != len(pages) {
				t.Fatalf("%s got %d pages, want %d: %v", format.name, len(files), len(pages), err)
			}
			file := func(page string) string {
				return filepath.Join(dir, strings.ReplaceAll(page, " ", format.separator)+format.ext)
			}
			for _, page := range pages {
				if _, err := os.Stat(file(page)); err != nil {
					t.Error(err)
				}
			}
			if _, err := os.Stat(file("agr harness create")); (err == nil) != preview {
				t.Fatalf("unexpected harness create page: %v", err)
			}
		}
	})
	cmd := exec.CommandContext(t.Context(), binary, "markdown", "--dir", t.TempDir())
	cmd.Env = append(os.Environ(), "AGR_UNSTABLE_PREVIEW=invalid")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "AGR_UNSTABLE_PREVIEW") {
		t.Fatalf("invalid setting: %s %v", out, err)
	}
}

func catalogPages(t *testing.T) []string {
	t.Helper()
	var pages []string
	var builtin func(*cobra.Command)
	builtin = func(c *cobra.Command) {
		pages = append(pages, c.CommandPath())
		for _, child := range c.Commands() {
			if child.IsAvailableCommand() && !child.IsAdditionalHelpTopicCommand() {
				builtin(child)
			}
		}
	}
	builtin(cli.RootCmd())
	registry, err := commands.Registry()
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range registry.Groups() {
		pages = append(pages, "agr "+strings.Join(group.Path, " "))
	}
	for def := range registry.All() {
		if !def.Spec.Hidden {
			pages = append(pages, "agr "+strings.Join(def.Spec.Path, " "))
		}
	}
	return pages
}
