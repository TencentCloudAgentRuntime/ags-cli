package apimeta_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// runtimeForbidden lists module/package prefixes that must never reach the CLI
// binary. Build-time metadata transforms belong to internal/apimeta/patch; the
// runtime metadata package itself may only depend on the standard library.
const (
	runtimePkg = "github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	cliCmd     = "github.com/TencentCloudAgentRuntime/ags-cli/cmd/agr"
)

var runtimeForbidden = []string{
	"github.com/evanphx/json-patch/v5",
	"go.yaml.in/yaml/v3",
	"github.com/spf13/viper",
	"github.com/go-viper/mapstructure/v2",
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch",
}

func envWithoutGOFLAGS() []string {
	env := os.Environ()
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.HasPrefix(entry, "GOFLAGS=") {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func goListDeps(t *testing.T, tags string, format string, importPath string) []string {
	t.Helper()
	// Always pass -tags (empty string for stable) and clear GOFLAGS so running
	// tests under GOFLAGS=-tags=preview still verifies both channels distinctly.
	args := []string{"list", "-tags", tags, "-deps"}
	if format != "" {
		args = append(args, "-f", format)
	}
	args = append(args, importPath)
	cmd := exec.Command("go", args...)
	cmd.Env = envWithoutGOFLAGS()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go %s: %v", strings.Join(args, " "), err)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

func matchesForbidden(dep, forbidden string) bool {
	return dep == forbidden || strings.HasPrefix(dep, forbidden+"/")
}

// TestRuntimeMetadataPackageStaysLean guards the split that keeps JSON patch,
// YAML decoding, and all non-stdlib dependencies out of internal/apimeta.
func TestRuntimeMetadataPackageStaysLean(t *testing.T) {
	for _, tc := range []struct {
		name string
		tags string
	}{
		{name: "stable", tags: ""},
		{name: "preview", tags: "preview"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := goListDeps(t, tc.tags, "{{.ImportPath}} {{.Standard}}", runtimePkg)
			seenSelf := false
			for _, line := range lines {
				if line == "" {
					continue
				}
				pkg, std, ok := strings.Cut(line, " ")
				if !ok {
					t.Fatalf("unexpected go list line %q", line)
				}
				if pkg == runtimePkg {
					seenSelf = true
					continue
				}
				if std != "true" {
					t.Errorf("%s (%s) depends on non-stdlib package %s", runtimePkg, tc.name, pkg)
				}
			}
			if !seenSelf {
				t.Fatalf("go list output for %s (%s) did not include %s", runtimePkg, tc.name, runtimePkg)
			}
		})
	}
}

// TestCLIBinaryStaysLean asserts the forbidden-dependency boundary at cmd/agr,
// matching both exact paths and slash-delimited subpackages.
func TestCLIBinaryStaysLean(t *testing.T) {
	for _, tc := range []struct {
		name string
		tags string
	}{
		{name: "stable", tags: ""},
		{name: "preview", tags: "preview"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps := goListDeps(t, tc.tags, "", cliCmd)
			if len(deps) == 0 {
				t.Fatalf("go list returned no dependencies for %s (%s)", cliCmd, tc.name)
			}
			for _, dep := range deps {
				for _, forbidden := range runtimeForbidden {
					if matchesForbidden(dep, forbidden) {
						t.Errorf("%s (%s) depends on forbidden package %s (matched %s)", cliCmd, tc.name, dep, forbidden)
					}
				}
			}
		})
	}
}
