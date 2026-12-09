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

var runtimeTargetOSes = []string{"linux", "darwin", "windows"}

func envForGoList(goos string) []string {
	env := os.Environ()
	filtered := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, "GOFLAGS=") || strings.HasPrefix(entry, "GOOS=") {
			continue
		}
		filtered = append(filtered, entry)
	}
	return append(filtered, "GOOS="+goos)
}

func goListDeps(t *testing.T, goos, tags, format, importPath string) []string {
	t.Helper()
	// Always pass -tags (empty string for stable), clear GOFLAGS, and pin GOOS
	// so tests check every shipped OS and channel regardless of host/CI env.
	args := []string{"list", "-tags", tags, "-deps"}
	if format != "" {
		args = append(args, "-f", format)
	}
	args = append(args, importPath)
	cmd := exec.Command("go", args...)
	cmd.Env = envForGoList(goos)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("GOOS=%s go %s: %v", goos, strings.Join(args, " "), err)
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func matchesForbidden(dep, forbidden string) bool {
	return dep == forbidden || strings.HasPrefix(dep, forbidden+"/")
}

// TestRuntimeMetadataPackageStaysLean guards the split that keeps JSON patch,
// YAML decoding, and all non-stdlib dependencies out of internal/apimeta.
func TestRuntimeMetadataPackageStaysLean(t *testing.T) {
	for _, goos := range runtimeTargetOSes {
		for _, tc := range []struct {
			name string
			tags string
		}{
			{name: "stable", tags: ""},
			{name: "preview", tags: "preview"},
		} {
			t.Run(goos+"/"+tc.name, func(t *testing.T) {
				lines := goListDeps(t, goos, tc.tags, "{{.ImportPath}} {{.Standard}}", runtimePkg)
				seenSelf := false
				for _, line := range lines {
					pkg, std, ok := strings.Cut(line, " ")
					if !ok {
						t.Fatalf("unexpected go list line %q", line)
					}
					if pkg == runtimePkg {
						seenSelf = true
						continue
					}
					if std != "true" {
						t.Errorf("%s (%s/%s) depends on non-stdlib package %s", runtimePkg, goos, tc.name, pkg)
					}
				}
				if !seenSelf {
					t.Fatalf("go list output for %s (%s/%s) did not include %s", runtimePkg, goos, tc.name, runtimePkg)
				}
			})
		}
	}
}

// TestCLIBinaryStaysLean asserts the forbidden-dependency boundary at cmd/agr,
// matching both exact paths and slash-delimited subpackages across all OS targets.
func TestCLIBinaryStaysLean(t *testing.T) {
	for _, goos := range runtimeTargetOSes {
		for _, tc := range []struct {
			name string
			tags string
		}{
			{name: "stable", tags: ""},
			{name: "preview", tags: "preview"},
		} {
			t.Run(goos+"/"+tc.name, func(t *testing.T) {
				deps := goListDeps(t, goos, tc.tags, "", cliCmd)
				seenSelf := false
				for _, dep := range deps {
					if dep == cliCmd {
						seenSelf = true
					}
					for _, forbidden := range runtimeForbidden {
						if matchesForbidden(dep, forbidden) {
							t.Errorf("%s (%s/%s) depends on forbidden package %s (matched %s)", cliCmd, goos, tc.name, dep, forbidden)
						}
					}
				}
				if !seenSelf {
					t.Fatalf("go list output for %s (%s/%s) did not include %s", cliCmd, goos, tc.name, cliCmd)
				}
			})
		}
	}
}
