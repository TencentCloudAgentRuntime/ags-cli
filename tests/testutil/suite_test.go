package testutil

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/onsi/gomega"
)

func TestBuildCLIBinaryCommandDisablesVCSStamping(t *testing.T) {
	cmd := buildCLIBinaryCommand("/tmp/agr")

	if !slices.Contains(cmd.Args, "-buildvcs=false") {
		t.Fatalf("expected build command to disable VCS stamping, got %v", cmd.Args)
	}
}

func TestLiveSuiteUsesExplicitSignedClient(t *testing.T) {
	gomega.RegisterTestingT(t)
	t.Setenv("AGR_INSECURE_SKIP_VERIFY", "1")
	t.Setenv("AGR_REGION", "unrelated-region")
	actions := make(chan string, 8)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-TC-Region") != "ap-test" || !strings.Contains(r.Header.Get("Authorization"), "Credential=suite-id/") {
			t.Error("request was not signed with the suite credentials and region")
		}
		var req apivalue.Object
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		action := r.Header.Get("X-TC-Action")
		select {
		case actions <- action:
		default:
			t.Error("too many API calls")
		}
		switch action {
		case "CreateSandboxTool":
			if !strings.HasPrefix(req.String("ToolName"), "agr-live-test-") || req.String("ToolType") != "code-interpreter" || req.String("DefaultTimeout") != "5m" || req.Object("NetworkConfiguration").String("NetworkMode") != "PUBLIC" {
				t.Errorf("create request = %#v", req)
			}
			_, _ = io.WriteString(w, `{"Response":{"ToolId":"sdt-live"}}`)
		case "DescribeSandboxToolList":
			if req.Display("ToolIds") != `["sdt-live"]` {
				t.Errorf("tool request = %#v", req)
			}
			_, _ = io.WriteString(w, `{"Response":{"SandboxToolSet":[{"Status":"ACTIVE"}]}}`)
		case "DescribeSandboxInstanceList":
			if req.Display("InstanceIds") != `["ins-live"]` {
				t.Errorf("instance request = %#v", req)
			}
			_, _ = io.WriteString(w, `{"Response":{"InstanceSet":[{"Status":"RUNNING"}]}}`)
		case "DeleteSandboxTool":
			if req.String("ToolId") != "sdt-live" {
				t.Errorf("delete request = %#v", req)
			}
			_, _ = io.WriteString(w, `{"Response":{"RequestId":"req-live"}}`)
		default:
			t.Errorf("unexpected action %q", action)
		}
	}))
	defer server.Close()
	cfg := LiveConfig{SecretID: "suite-id", SecretKey: "suite-key", Region: "ap-test", CloudEndpoint: strings.TrimPrefix(server.URL, "https://"), EventuallyTimeout: 3 * time.Second}
	api, err := newLiveClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	previous := state
	t.Cleanup(func() { state = previous })
	state = &SuiteState{Config: cfg, api: api}
	if got := state.EnsureToolID(t.Context()); got != "sdt-live" {
		t.Fatalf("tool = %q", got)
	}
	WaitForInstanceStatus(t.Context(), "ins-live", "RUNNING")
	CleanupSuite()
	close(actions)
	var got []string
	for action := range actions {
		got = append(got, action)
	}
	if !slices.Equal(got, []string{"CreateSandboxTool", "DescribeSandboxToolList", "DescribeSandboxInstanceList", "DeleteSandboxTool"}) {
		t.Fatalf("actions = %v", got)
	}
}
