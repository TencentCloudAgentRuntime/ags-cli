package harness

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
)

func TestEndpointCheckRedactsProbeError(t *testing.T) {
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("rejected " + testToken + " with fixed-key")
	}}
	cfg := &config.Config{Region: "ap-guangzhou", Domain: "example.com", Auth: config.AuthConfig{SecretID: "fake-id", SecretKey: "fixed-key"}}
	for _, show := range []bool{false, true} {
		plane := &webPlane{}
		deps := command.Deps{Config: cfg, ControlPlane: plane, Deployments: plane}
		result, err := invocation.Execute(t.Context(), endpointDef(), invocation.FromDeps(deps), func() (command.Request, error) {
			return command.Request{
				ArgValues: map[string]string{"harness-id": "hns-test"},
				Flags:     map[string]command.FlagValue{"check": {Bool: true}, "show-token": {Bool: show}},
			}, nil
		})
		if err != nil || result == nil || result.Failure == nil {
			t.Fatalf("expected failed check, got result=%+v err=%v", result, err)
		}
		data := result.Data.(map[string]any)
		check := data["Check"].(map[string]any)["Error"].(string)
		var text strings.Builder
		result.Text(&text)
		const want = "rejected [REDACTED] with [REDACTED]"
		if !strings.Contains(check, want) || !strings.Contains(text.String(), want) || !strings.Contains(result.Failure.Message, want) {
			t.Errorf("show=%v check=%q text=%q failure=%q", show, check, text.String(), result.Failure.Message)
		}
		headers, _ := data["Headers"].(map[string]string)
		if (headers[harnesscli.AccessTokenHeader] == testToken) != show || strings.Count(text.String(), testToken) != len(headers) {
			t.Errorf("show=%v headers=%v text=%q", show, headers, text.String())
		}
	}
}
