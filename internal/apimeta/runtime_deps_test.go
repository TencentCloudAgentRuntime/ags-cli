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
	cloudSDK   = "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud"
	agentSDK   = "github.com/TencentCloudAgentRuntime/ags-go-sdk"
	runtimePkg = "github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	cliCmd     = "github.com/TencentCloudAgentRuntime/ags-cli/cmd/agr"
)

var runtimeForbidden = []string{
	cloudSDK + "/ags",
	agentSDK + "/sandbox/core",
	agentSDK + "/sandbox/code",
	"github.com/evanphx/json-patch/v5",
	"go.yaml.in/yaml/v3",
	"github.com/spf13/viper",
	"github.com/go-viper/mapstructure/v2",
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch",
}

type releaseTarget struct {
	goos   string
	goarch string
}

// releaseTargets matches the five GOOS/GOARCH pairs shipped by release.yml
// with CGO_ENABLED=0.
var releaseTargets = []releaseTarget{
	{goos: "linux", goarch: "amd64"},
	{goos: "linux", goarch: "arm64"},
	{goos: "darwin", goarch: "amd64"},
	{goos: "darwin", goarch: "arm64"},
	{goos: "windows", goarch: "amd64"},
}

func envForGoList(target releaseTarget) []string {
	env := os.Environ()
	filtered := make([]string, 0, len(env)+4)
	for _, entry := range env {
		if strings.HasPrefix(entry, "GOFLAGS=") ||
			strings.HasPrefix(entry, "GOOS=") ||
			strings.HasPrefix(entry, "GOARCH=") ||
			strings.HasPrefix(entry, "CGO_ENABLED=") {
			continue
		}
		filtered = append(filtered, entry)
	}
	// Pass an explicit non-empty GOFLAGS so Go does not fall back to a
	// persisted GOENV value (for example GOFLAGS=-race breaking windows/amd64).
	return append(filtered,
		"GOFLAGS=-buildvcs=false",
		"CGO_ENABLED=0",
		"GOOS="+target.goos,
		"GOARCH="+target.goarch,
	)
}

func goListDeps(t *testing.T, target releaseTarget, tags, format, importPath string) []string {
	t.Helper()
	// Always pass -tags (empty string for stable) and pin release build env
	// vars so every shipped OS/arch/channel combination is verified reliably.
	args := []string{"list", "-tags", tags, "-deps"}
	if format != "" {
		args = append(args, "-f", format)
	}
	args = append(args, importPath)
	cmd := exec.Command("go", args...)
	cmd.Env = envForGoList(target)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("CGO_ENABLED=0 GOOS=%s GOARCH=%s go %s: %v", target.goos, target.goarch, strings.Join(args, " "), err)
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
	for _, target := range releaseTargets {
		for _, tc := range []struct {
			name string
			tags string
		}{
			{name: "stable", tags: ""},
			{name: "preview", tags: "preview"},
		} {
			label := target.goos + "/" + target.goarch + "/" + tc.name
			t.Run(label, func(t *testing.T) {
				lines := goListDeps(t, target, tc.tags, "{{.ImportPath}} {{.Standard}}", runtimePkg)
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
						t.Errorf("%s (%s) depends on non-stdlib package %s", runtimePkg, label, pkg)
					}
				}
				if !seenSelf {
					t.Fatalf("go list output for %s (%s) did not include %s", runtimePkg, label, runtimePkg)
				}
			})
		}
	}
}

// TestCLIBinaryStaysLean asserts the forbidden-dependency boundary at cmd/agr,
// matching both exact paths and slash-delimited subpackages across all release
// OS/arch/channel builds.
func TestCLIBinaryStaysLean(t *testing.T) {
	for _, target := range releaseTargets {
		for _, tc := range []struct {
			name string
			tags string
		}{
			{name: "stable", tags: ""},
			{name: "preview", tags: "preview"},
		} {
			label := target.goos + "/" + target.goarch + "/" + tc.name
			t.Run(label, func(t *testing.T) {
				deps := goListDeps(t, target, tc.tags, "", cliCmd)
				seenSelf := false
				for _, dep := range deps {
					if dep == cliCmd {
						seenSelf = true
					}
					for _, forbidden := range runtimeForbidden {
						if matchesForbidden(dep, forbidden) {
							t.Errorf("%s (%s) depends on forbidden package %s (matched %s)", cliCmd, label, dep, forbidden)
						}
					}
				}
				if !seenSelf {
					t.Fatalf("go list output for %s (%s) did not include %s", cliCmd, label, cliCmd)
				}
			})
		}
	}
}

// Include test variants so a fixture cannot reintroduce the CLI through a helper.
func TestCommandsDoNotDependOnCLI(t *testing.T) {
	const base = "github.com/TencentCloudAgentRuntime/ags-cli/internal/"
	for _, tags := range []string{"", "preview"} {
		cmd := exec.Command("go", "list", "-deps", "-test", "-tags", tags, "../commands/...")
		cmd.Env = append(os.Environ(), "GOFLAGS=-buildvcs=false")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list -tags=%q: %v\n%s", tags, err, out)
		}
		seenRoot := false
		for _, dep := range strings.Fields(string(out)) {
			if matchesForbidden(dep, base+"cli") {
				t.Errorf("commands depend on %s (tags=%q)", dep, tags)
			}
			if dep == base+"commands" {
				seenRoot = true
			}
		}
		if !seenRoot {
			t.Fatalf("go list did not include the commands package (tags=%q)", tags)
		}
	}
}
