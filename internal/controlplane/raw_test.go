package controlplane

import (
	"context"
	"errors"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

func TestRawAPIClientUsesInjectedSender(t *testing.T) {
	config.SetSecretID("sid")
	config.SetSecretKey("skey")
	var gotAction, gotEndpoint string
	var gotPayload []byte
	client := RawAPIClient{Sender: func(_ context.Context, action, cloudEndpoint string, payload []byte) ([]byte, error) {
		gotAction = action
		gotEndpoint = cloudEndpoint
		gotPayload = append([]byte(nil), payload...)
		return []byte(`{"Response":{"ok":true}}`), nil
	}}

	result, err := client.RawCall(context.Background(), "DescribeSandboxInstanceList", []byte(`{"Limit":1}`))
	if err != nil {
		t.Fatalf("RawCall returned error: %v", err)
	}
	if gotAction != "DescribeSandboxInstanceList" || gotEndpoint != "ags.tencentcloudapi.com" || string(gotPayload) != `{"Limit":1}` {
		t.Fatalf("sender got action=%q endpoint=%q payload=%q", gotAction, gotEndpoint, gotPayload)
	}
	if len(result.Warnings) != 1 || result.MetaExtra["Action"] != "DescribeSandboxInstanceList" {
		t.Fatalf("result = %#v", result)
	}
	response := result.Response.(map[string]any)
	if response["Response"] == nil {
		t.Fatalf("response = %#v", result.Response)
	}
}

func TestRawAPIClientKeepsNonJSONResponseAsString(t *testing.T) {
	config.SetSecretID("sid")
	config.SetSecretKey("skey")
	client := RawAPIClient{Sender: func(context.Context, string, string, []byte) ([]byte, error) {
		return []byte("plain text"), nil
	}}
	result, err := client.RawCall(context.Background(), "Action", []byte(`{}`))
	if err != nil {
		t.Fatalf("RawCall returned error: %v", err)
	}
	if result.Response != "plain text" {
		t.Fatalf("response = %#v", result.Response)
	}
}

func TestRawAPIClientReturnsSenderError(t *testing.T) {
	config.SetSecretID("sid")
	config.SetSecretKey("skey")
	client := RawAPIClient{Sender: func(context.Context, string, string, []byte) ([]byte, error) {
		return nil, errors.New("boom")
	}}
	_, err := client.RawCall(context.Background(), "Action", []byte(`{}`))
	if err == nil || err.Error() != "api call Action: boom" {
		t.Fatalf("error = %v, want wrapped sender error", err)
	}
}

func TestWorkflowCallClassifiesSDKError(t *testing.T) {
	config.SetSecretID("sid")
	config.SetSecretKey("skey")

	sdkErr := sdkerrors.NewTencentCloudSDKError("AuthFailure", "invalid secret key", "req-123")
	sdk := &SDK{
		RawSender: func(context.Context, string, string, []byte) ([]byte, error) {
			return nil, sdkErr
		},
	}

	_, err := sdk.Call(context.Background(), "CreateWorkloadIdentity", map[string]any{"Name": "x"})
	if err == nil {
		t.Fatal("expected error from workflow")
	}
	cliErr, ok := err.(*output.CLIError)
	if !ok {
		t.Fatalf("expected *output.CLIError, got %T: %v", err, err)
	}
	if cliErr.Failure == nil {
		t.Fatal("expected non-nil Failure")
	}
	if cliErr.Failure.Kind != output.KindAuthOrPermission {
		t.Fatalf("Kind = %q, want %q (AuthFailure should classify as auth)", cliErr.Failure.Kind, output.KindAuthOrPermission)
	}
	if cliErr.Failure.Code != "AuthFailure" {
		t.Fatalf("Code = %q, want AuthFailure", cliErr.Failure.Code)
	}
	if cliErr.Failure.Details["RequestId"] != "req-123" {
		t.Fatalf("RequestId detail = %v, want req-123", cliErr.Failure.Details["RequestId"])
	}
}

func TestWorkflowCallUnwrapsInnerResponse(t *testing.T) {
	config.SetSecretID("sid")
	config.SetSecretKey("skey")

	sdk := &SDK{
		RawSender: func(context.Context, string, string, []byte) ([]byte, error) {
			return []byte(`{"Response":{"WorkloadIdentityId":"wi-1","RequestId":"rid-omit"}}`), nil
		},
	}

	inner, err := sdk.Call(context.Background(), "CreateWorkloadIdentity", map[string]any{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if inner["WorkloadIdentityId"] != "wi-1" {
		t.Fatalf("WorkloadIdentityId = %v, want wi-1", inner["WorkloadIdentityId"])
	}
	if _, present := inner["RequestId"]; present {
		t.Fatalf("RequestId should be stripped from inner Response, got %v", inner["RequestId"])
	}
}
