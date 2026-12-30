package controlplane

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

func TestSDKDeploymentWorkflowCapabilities(t *testing.T) {
	config.SetSecretID("sid")
	config.SetSecretKey("skey")
	id := "dpl-a1b2c3d4"
	sdk := &SDK{RawSender: func(_ context.Context, action, _ string, raw []byte) ([]byte, error) {
		if string(raw) != `{"DeploymentId":"dpl-a1b2c3d4"}` {
			t.Fatalf("%s request = %s", action, raw)
		}
		switch action {
		case "DescribeDeployment":
			return []byte(`{"Response":{"Deployment":{"DeploymentId":"dpl-a1b2c3d4"}}}`), nil
		case "AcquireDeploymentToken":
			return []byte(`{"Response":{"Token":"dpt_secret","ExpiresAt":"2026-08-26T08:00:00Z"}}`), nil
		default:
			t.Fatalf("unexpected action %s", action)
			return nil, nil
		}
	}}
	got, err := sdk.GetDeployment(context.Background(), id)
	if err != nil || got.String("DeploymentId") != id {
		t.Fatalf("GetDeployment() = (%v, %v)", got, err)
	}
	var scope redact.SecretScope
	defer scope.Close()
	credential, err := sdk.GetDeploymentToken(redact.WithScope(t.Context(), &scope), id)
	if err != nil || credential.String("Token") != "dpt_secret" {
		t.Fatalf("GetDeploymentToken() = (%#v, %v)", credential, err)
	}

	if redact.New(&scope).RedactString(credential.String("Token")) != "[REDACTED]" {
		t.Fatal("deployment token was not registered in the caller's scope")
	}

	exact := output.NewCLIError(&output.Failure{Code: "ResourceNotFound.Deployment", Kind: output.KindNotFound, Message: "missing", Hint: "hint"})
	other := output.NewCLIError(&output.Failure{Code: "ResourceNotFound.SandboxTool", Kind: output.KindNotFound, Message: "missing", Hint: "hint"})
	if !sdk.IsDeploymentNotFound(exact) || sdk.IsDeploymentNotFound(other) || sdk.IsDeploymentNotFound(errors.New("ResourceNotFound.Deployment")) {
		t.Fatal("IsDeploymentNotFound must match only the structured exact API code")
	}
}

func TestGetDeploymentNullResponse(t *testing.T) {
	signedServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"Response":{"Deployment":null,"RequestId":"req-123"}}`)
	})
	sdk := &SDK{}
	_, err := sdk.GetDeployment(t.Context(), "dpl-test")
	var cliErr *output.CLIError
	if !sdk.IsDeploymentNotFound(err) || !errors.As(err, &cliErr) ||
		cliErr.ExitCode != output.ExitGenericError || cliErr.Failure.Kind != output.KindNotFound ||
		cliErr.Failure.Code != "ResourceNotFound.Deployment" || cliErr.Failure.Details["RequestId"] != "req-123" {
		t.Fatalf("unexpected null deployment failure: %#v, %v", cliErr, err)
	}
}
