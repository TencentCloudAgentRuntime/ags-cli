package root_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("agr update command", func() {
	var cli *testutil.CLI

	BeforeEach(func() {
		cli = testutil.NewCLI()
		DeferCleanup(cli.Cleanup)
	})

	// Tests that call the real VERSION endpoint are guarded by AGR_LIVE_TEST.
	// They are skipped in CI unless the env var is set, avoiding flakes from
	// network unavailability.

	It("checks for updates in text mode", func() {
		if os.Getenv("AGR_LIVE_TEST") == "" {
			Skip("requires network (set AGR_LIVE_TEST=1)")
		}
		result := cli.Run(context.Background(), "update")
		result.ExpectSuccess()
		Expect(result.Stdout).To(ContainSubstring("Current:"))
		Expect(result.Stdout).To(ContainSubstring("Latest:"))
	})

	It("checks for updates with --check flag", func() {
		if os.Getenv("AGR_LIVE_TEST") == "" {
			Skip("requires network (set AGR_LIVE_TEST=1)")
		}
		result := cli.Run(context.Background(), "update", "--check")
		result.ExpectSuccess()
		Expect(result.Stdout).To(ContainSubstring("Current:"))
	})

	It("returns JSON envelope with update data", func() {
		if os.Getenv("AGR_LIVE_TEST") == "" {
			Skip("requires network (set AGR_LIVE_TEST=1)")
		}
		result := cli.Run(context.Background(), "--output", "json", "update")
		result.ExpectSuccess()
		env := result.Envelope()
		Expect(env.Command).To(Equal("update"))
		Expect(env.Status).To(Equal("succeeded"))
		Expect(env.Data).To(HaveKey("current"))
		Expect(env.Data).To(HaveKey("latest"))
		Expect(env.Data).To(HaveKey("update_available"))
	})

	// The following tests do NOT depend on network — they verify suppression
	// behavior which does not call the remote endpoint.

	It("does not show background update notice for 'agr update' itself", func() {
		if os.Getenv("AGR_LIVE_TEST") == "" {
			Skip("requires network (set AGR_LIVE_TEST=1)")
		}
		result := cli.Run(context.Background(), "update")
		result.ExpectSuccess()
		Expect(result.Stderr).NotTo(ContainSubstring("Update available"))
	})

	It("does not show update notice in non-interactive mode", func() {
		result := cli.Run(context.Background(), "--non-interactive", "version")
		result.ExpectSuccess()
		Expect(result.Stderr).NotTo(ContainSubstring("Update available"))
	})

	It("does not show update notice in JSON mode", func() {
		result := cli.Run(context.Background(), "--output", "json", "version")
		result.ExpectSuccess()
		Expect(result.Stderr).NotTo(ContainSubstring("Update available"))
	})
})

// The live suite requires credentials. Build a separate CLI for offline checks
// and pass the build tags explicitly to the child go build.
func buildUpdateCLI(t *testing.T, tags string) *testutil.CLI {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "agr")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=false", "-tags="+tags, "-o", bin, "../../cmd/agr")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build agr: %v\n%s", err, out)
	}
	return &testutil.CLI{BinaryPath: bin, Home: t.TempDir()}
}

func TestUpdateIgnoresTestVersionURL(t *testing.T) {
	cli := buildUpdateCLI(t, "")
	override := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to _TEST_VERSION_URL: %s %s", r.Method, r.URL)
	}))
	defer override.Close()

	// Observe the HTTPS destination without forwarding traffic to the CDN.
	var connected atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "dl.tencentags.com:443" {
			t.Errorf("unexpected request: %s %s", r.Method, r.Host)
		} else {
			connected.Store(true)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	cli.ExtraEnv = []string{"_TEST_VERSION_URL=" + override.URL, "HTTPS_PROXY=" + proxy.URL, "NO_PROXY=", "no_proxy="}
	result := cli.Run(t.Context(), "update", "-o", "json")
	if !connected.Load() || result.ExitCode == 0 {
		t.Fatalf("expected failed connection to official version server: %s", result.Diagnostics())
	}
	var env testutil.Envelope
	if err := json.Unmarshal([]byte(result.Stdout), &env); err != nil || env.Failure == nil || env.Failure.Code != "UPDATE_CHECK_FAILED" {
		t.Fatalf("expected UPDATE_CHECK_FAILED: %s", result.Diagnostics())
	}
}
