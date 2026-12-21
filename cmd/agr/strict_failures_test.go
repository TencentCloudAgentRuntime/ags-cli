package main

import (
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
)

func TestMain(m *testing.M) {
	cli.EnableStrictFailureCodeCheck()
	m.Run()
}

func TestStrictDeploymentProxyNullResponse(t *testing.T) {
	server, requests := cleanupPolicyServer(t, func(action string, payload map[string]any) string {
		if action != "DescribeDeployment" || payload["DeploymentId"] != "dpl-test" {
			t.Errorf("unexpected request: %s %v", action, payload)
		}
		return `{"Response":{"Deployment":null,"RequestId":"req-123"}}`
	})
	stdout, stderr, err := runTokenCLI(t, server, t.TempDir(), nil, []string{"deployment", "proxy", "dpl-test", "3000:8080"})
	if len(requests) != 1 || exitCodeOf(err) != 1 || !strings.Contains(stderr, "ResourceNotFound.Deployment") || strings.Contains(stderr, "panic:") {
		t.Fatalf("deployment proxy: %v stdout=%s stderr=%s", err, stdout, stderr)
	}
}
