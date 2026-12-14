package testutil

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cloudapi"
	ginkgo "github.com/onsi/ginkgo/v2"
	gomega "github.com/onsi/gomega"
)

var state *SuiteState

// SuiteState holds shared live-test resources such as the built binary, Cloud API
// client, and resources created for cleanup.
type SuiteState struct {
	BinaryPath string
	BuildDir   string
	Config     LiveConfig
	api        *cloudapi.Caller
	toolID     string
	createdIDs []string
}

// RunSpecs wires Gomega into Ginkgo and runs the named suite.
func RunSpecs(t *testing.T, description string) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, description)
}

// SetupSuite loads live-test configuration, builds the CLI binary, and creates
// the shared signed Cloud API client.
func SetupSuite() {
	cfg := LoadConfig()
	if missing := cfg.Missing(); len(missing) > 0 {
		ginkgo.Skip(fmt.Sprintf("live AGR tests require Tencent Cloud credentials from environment or ~/.agr/config.toml; missing %v", missing))
	}

	repoRoot, err := FindRepoRoot()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	buildDir, err := os.MkdirTemp("", "ags-cli-live-tests-*")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	binaryName := "agr"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binaryPath := filepath.Join(buildDir, binaryName)

	cmd := buildCLIBinaryCommand(binaryPath)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	gomega.Expect(cmd.Run()).To(gomega.Succeed(), "go build failed\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())

	api, err := newLiveClient(cfg)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	state = &SuiteState{BinaryPath: binaryPath, BuildDir: buildDir, Config: cfg, api: api}
	ginkgo.GinkgoWriter.Printf("AGR live tests initialized: binary=%s region=%s\n", binaryPath, cfg.Region)
}

func buildCLIBinaryCommand(binaryPath string) *exec.Cmd {
	return exec.Command("go", "build", "-buildvcs=false", "-o", binaryPath, "./cmd/agr")
}

// CleanupSuite removes test-created tools and the temporary binary directory
// unless the live-test config asks to keep them.
func CleanupSuite() {
	if state == nil {
		return
	}
	if !state.Config.KeepResources {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		for i := len(state.createdIDs) - 1; i >= 0; i-- {
			id := state.createdIDs[i]
			if _, err := state.call(ctx, "DeleteSandboxTool", apivalue.Object{"ToolId": id}); err != nil {
				ginkgo.GinkgoWriter.Printf("Warning: failed to delete test tool %s: %v\n", id, err)
			}
		}
	}
	if state.BuildDir != "" && !state.Config.KeepBinary {
		if err := os.RemoveAll(state.BuildDir); err != nil {
			ginkgo.GinkgoWriter.Printf("Warning: failed to remove test build dir %s: %v\n", state.BuildDir, err)
		}
	}
}

// State returns the initialized suite state and fails the current spec when the
// suite was not set up.
func State() *SuiteState {
	gomega.ExpectWithOffset(1, state).NotTo(gomega.BeNil(), "testutil.SetupSuite must run before tests")
	return state
}

// FindRepoRoot walks upward from the current working directory until it finds
// the repository go.mod.
func FindRepoRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for dir := wd; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found from %s", wd)
		}
	}
}

func newLiveClient(cfg LiveConfig) (*cloudapi.Caller, error) {
	endpoint := firstNonEmpty(cfg.CloudEndpoint, "ags.tencentcloudapi.com")
	return cloudapi.New(cfg.SecretID, cfg.SecretKey, cfg.Region, endpoint)
}

// Use the suite's credentials and endpoint independently of CLI process globals.
func (s *SuiteState) call(ctx context.Context, action string, request apivalue.Object) (apivalue.Object, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	body, err := s.api.Call(ctx, action, payload)
	if err != nil {
		return nil, err
	}
	var envelope struct{ Response apivalue.Object }
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil {
		return nil, fmt.Errorf("%s: invalid response: %w", action, err)
	}
	if envelope.Response == nil {
		return nil, fmt.Errorf("%s: missing Response", action)
	}
	if failure := envelope.Response.Object("Error"); failure != nil {
		return nil, fmt.Errorf("%s: %s: %s (request %s)", action, failure.String("Code"), failure.String("Message"), envelope.Response.String("RequestId"))
	}
	return envelope.Response, nil
}

// EnsureToolID returns a configured test tool or creates one for the suite.
func (s *SuiteState) EnsureToolID(ctx context.Context) string {
	if s.Config.ToolID != "" {
		return s.Config.ToolID
	}
	if s.toolID != "" {
		return s.toolID
	}

	resp, err := s.call(ctx, "CreateSandboxTool", apivalue.Object{
		"ToolName":             fmt.Sprintf("agr-live-test-%d", time.Now().UnixNano()),
		"ToolType":             "code-interpreter",
		"DefaultTimeout":       "5m",
		"NetworkConfiguration": apivalue.Object{"NetworkMode": "PUBLIC"},
	})
	gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
	s.toolID = resp.String("ToolId")
	gomega.ExpectWithOffset(1, s.toolID).NotTo(gomega.BeEmpty())
	s.createdIDs = append(s.createdIDs, s.toolID)
	s.WaitForToolStatus(ctx, s.toolID, "ACTIVE")
	return s.toolID
}

// WaitForToolStatus polls the Cloud API until the tool reaches one of the
// expected statuses.
func (s *SuiteState) WaitForToolStatus(ctx context.Context, toolID string, statuses ...string) {
	s.waitForStatus(ctx, "DescribeSandboxToolList", apivalue.Object{"ToolIds": []string{toolID}}, "SandboxToolSet", statuses)
}

func (s *SuiteState) waitForStatus(ctx context.Context, action string, request apivalue.Object, field string, statuses []string) {
	gomega.EventuallyWithOffset(2, func(g gomega.Gomega) string {
		response, err := s.call(ctx, action, request)
		g.Expect(err).NotTo(gomega.HaveOccurred())
		items, err := response.ReadObjects(field)
		g.Expect(err).NotTo(gomega.HaveOccurred())
		g.Expect(items).NotTo(gomega.BeEmpty())
		return items[0].String("Status")
	}, s.Config.EventuallyTimeout, 10*time.Second).Should(gomega.BeElementOf(statuses))
}

// ContainsAny reports whether value contains any of the provided substrings.
func ContainsAny(value string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}
