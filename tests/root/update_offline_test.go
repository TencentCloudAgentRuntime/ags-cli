//go:build agr_update_test

package root_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil"
	. "github.com/onsi/gomega"
)

func TestUpdateOffline(t *testing.T) {
	cli := buildUpdateCLI(t, "agr_update_test")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "v99.0.0\n")
	}))
	defer server.Close()
	cli.ExtraEnv = []string{"_TEST_VERSION_URL=" + server.URL, "HTTPS_PROXY=http://127.0.0.1:1", "NO_PROXY=", "no_proxy="}

	t.Run("text", func(t *testing.T) {
		g := NewWithT(t)
		result := cli.Run(t.Context(), "update")
		g.Expect(result.ExitCode).To(Equal(0), result.Diagnostics())
		g.Expect(result.Stdout).To(ContainSubstring("Current:"))
		g.Expect(result.Stdout).To(ContainSubstring("Latest:  v99.0.0"))
		g.Expect(result.Stdout).To(ContainSubstring("Update available"))
		g.Expect(result.Stdout).To(ContainSubstring("Run: curl -fsSL https://dl.tencentags.com/agr-cli/latest/install.sh | sh"))
	})

	t.Run("json", func(t *testing.T) {
		g := NewWithT(t)
		result := cli.Run(t.Context(), "update", "-o", "json")
		g.Expect(result.ExitCode).To(Equal(0), result.Diagnostics())
		var env testutil.Envelope
		g.Expect(json.Unmarshal([]byte(result.Stdout), &env)).To(Succeed())
		g.Expect(env.SchemaVersion).To(Equal("agr.v1"))
		g.Expect(env.Command).To(Equal("update"))
		g.Expect(env.Status).To(Equal("succeeded"))
		g.Expect(env.Data["latest"]).To(Equal("v99.0.0"))
		g.Expect(env.Data["update_available"]).To(BeTrue())
		g.Expect(env.Data["install_command"]).To(Equal("curl -fsSL https://dl.tencentags.com/agr-cli/latest/install.sh | sh"))
	})
}
