package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	apimetapatch "github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/token"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

func TestMappedCallPreservesClassifiedCauseAndContext(t *testing.T) {
	config.SetSecretID("fake")
	config.SetSecretKey("fake")
	cause := sdkerrors.NewTencentCloudSDKError("AuthFailure.Test", "denied", "req-test")
	original := output.NewCLIError(&output.Failure{Code: "CUSTOM", Kind: output.KindConflict, Message: "classified", Hint: "hint"}).WithCause(cause)
	sdk := &SDK{RawSender: func(context.Context, string, string, []byte) ([]byte, error) {
		return nil, fmt.Errorf("transport operation: %w", original)
	}}
	_, err := sdk.Call(t.Context(), "DescribeSandboxInstanceList", map[string]any{})
	var classified *output.CLIError
	if !errors.As(err, &classified) || classified.Failure.Code != "CUSTOM" || !errors.Is(err, cause) {
		t.Fatalf("classification lost: %v", err)
	}
	if !strings.Contains(errors.Unwrap(classified).Error(), "transport operation") {
		t.Fatalf("context lost: %v", err)
	}
}

func TestSDKCallSendsEmptyObjectForNilRequest(t *testing.T) {
	config.SetSecretID("fake")
	config.SetSecretKey("fake")
	var sent string
	sdk := &SDK{RawSender: func(_ context.Context, _, _ string, body []byte) ([]byte, error) {
		sent = string(body)
		return []byte(`{"Response":{"InstanceSet":[]}}`), nil
	}}
	if _, err := sdk.Call(t.Context(), "DescribeSandboxInstanceList", nil); err != nil {
		t.Fatal(err)
	}
	if sent != "{}" {
		t.Fatalf("sent %q, want {}", sent)
	}
}

func TestUnsignedRequestAndResponse(t *testing.T) {
	config.SetSecretID("fake")
	config.SetSecretKey("fake")
	const large = "9223372036854775808"
	for _, tc := range []struct{ object, field string }{
		{"DescribeSandboxInstanceListRequest", "Limit"},
		{"DescribeSandboxInstanceListResponse", "TotalCount"},
	} {
		t.Run(tc.object, func(t *testing.T) {
			spec := testContract(t)
			for i := range spec.Objects[tc.object].Members {
				field := &spec.Objects[tc.object].Members[i]
				if field.Name == tc.field {
					field.Type, field.Member = "uint64", "uint64"
				}
			}
			calls := 0
			sdk := &SDK{Contract: spec, RawSender: func(_ context.Context, _, _ string, body []byte) ([]byte, error) {
				calls++
				if tc.field == "Limit" && !strings.Contains(string(body), large) {
					t.Errorf("request lost unsigned value: %s", body)
				}
				return []byte(`{"Response":{"TotalCount":` + large + `,"InstanceSet":[]}}`), nil
			}}
			request := map[string]any{}
			if tc.field == "Limit" {
				request["Limit"] = json.Number(large)
			}
			response, err := sdk.Call(t.Context(), "DescribeSandboxInstanceList", request)
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 || response["TotalCount"] != json.Number(large) {
				t.Fatalf("response=%v calls=%d err=%v", response, calls, err)
			}
		})
	}
}

func testContract(t *testing.T) *apimeta.Spec {
	t.Helper()
	contract, err := apimetapatch.LoadContract("../../api/ags/v20250920", apimeta.Stable)
	if err != nil {
		t.Fatal(err)
	}
	return contract.Spec
}

func TestValidateRequestAcceptsWAAComputerConfiguration(t *testing.T) {
	validComputer := map[string]any{
		"WAAConfiguration": map[string]any{
			"ImageId":    "img-test",
			"Resolution": map[string]any{"Width": json.Number("1920"), "Height": json.Number("1080")},
			"InitScript": map[string]any{"Type": "python", "Content": "print('ok')", "TimeoutSeconds": json.Number("30")},
		},
	}
	validWithEmptyScript := map[string]any{
		"WAAConfiguration": map[string]any{
			"InitScript": map[string]any{"Content": ""},
		},
	}
	for _, channel := range []apimeta.Channel{apimeta.Stable, apimeta.Preview} {
		t.Run(string(channel), func(t *testing.T) {
			contract, err := apimetapatch.LoadContract("../../api/ags/v20250920", channel)
			if err != nil {
				t.Fatal(err)
			}
			spec := contract.Spec
			cases := []struct {
				action  string
				payload map[string]any
			}{
				{"StartSandboxInstance", map[string]any{"ToolId": "sdt-test", "ComputerConfiguration": validComputer}},
				{"StartSandboxInstance", map[string]any{"ToolId": "sdt-test", "ComputerConfiguration": validWithEmptyScript}},
				{"CreateSandboxTool", map[string]any{"ToolName": "tool", "ToolType": "waa", "NetworkConfiguration": map[string]any{"NetworkMode": "PUBLIC"}, "ComputerConfiguration": validComputer}},
				{"UpdateSandboxTool", map[string]any{"ToolId": "sdt-test", "ComputerConfiguration": validComputer}},
			}
			for _, tc := range cases {
				if err := spec.ValidateRequest(tc.action, tc.payload); err != nil {
					t.Errorf("%s valid payload rejected: %v", tc.action, err)
				}
			}
		})
	}
}

func TestValidateRequestRejectsInvalidWAAComputerConfiguration(t *testing.T) {
	base := map[string]any{
		"WAAConfiguration": map[string]any{
			"ImageId":    "img-test",
			"Resolution": map[string]any{"Width": json.Number("1920"), "Height": json.Number("1080")},
			"InitScript": map[string]any{"Type": "powershell", "Content": "ok", "TimeoutSeconds": json.Number("30")},
		},
	}
	invalid := []struct {
		name    string
		payload map[string]any
	}{
		{"unknown WAA field", map[string]any{"WAAConfiguration": map[string]any{"Unknown": true}}},
		{"unknown Resolution field", map[string]any{"WAAConfiguration": map[string]any{"Resolution": map[string]any{"Unknown": true}}}},
		{"unknown InitScript field", map[string]any{"WAAConfiguration": map[string]any{"InitScript": map[string]any{"Unknown": true}}}},
		{"Width string", map[string]any{"WAAConfiguration": map[string]any{"Resolution": map[string]any{"Width": "1920"}}}},
		{"TimeoutSeconds float", map[string]any{"WAAConfiguration": map[string]any{"InitScript": map[string]any{"TimeoutSeconds": json.Number("1.5")}}}},
		{"Content number", map[string]any{"WAAConfiguration": map[string]any{"InitScript": map[string]any{"Content": 123}}}},
		{"unknown top-level field", map[string]any{"Unknown": true}},
	}
	for _, channel := range []apimeta.Channel{apimeta.Stable, apimeta.Preview} {
		t.Run(string(channel), func(t *testing.T) {
			contract, err := apimetapatch.LoadContract("../../api/ags/v20250920", channel)
			if err != nil {
				t.Fatal(err)
			}
			spec := contract.Spec
			for _, action := range []string{"StartSandboxInstance", "CreateSandboxTool", "UpdateSandboxTool"} {
				for _, tc := range invalid {
					payload := map[string]any{"ComputerConfiguration": base}
					if tc.name == "unknown top-level field" {
						payload = map[string]any{"ComputerConfiguration": base, "Unknown": true}
					} else {
						payload["ComputerConfiguration"] = tc.payload
					}
					switch action {
					case "StartSandboxInstance":
						payload["ToolId"] = "sdt-test"
					case "CreateSandboxTool":
						payload["ToolName"] = "tool"
						payload["ToolType"] = "waa"
						payload["NetworkConfiguration"] = map[string]any{"NetworkMode": "PUBLIC"}
					case "UpdateSandboxTool":
						payload["ToolId"] = "sdt-test"
					}
					t.Run(action+"/"+tc.name, func(t *testing.T) {
						if err := spec.ValidateRequest(action, payload); err == nil {
							t.Fatalf("accepted %#v", payload)
						}
					})
				}
			}
		})
	}
}

func TestMappedValidationAndTokenCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	config.SetSecretID("fake")
	config.SetSecretKey("fake")
	spec := testContract(t)
	spec.Objects["StartSandboxInstanceRequest"].Members = append(spec.Objects["StartSandboxInstanceRequest"].Members, apimeta.Member{Name: "Future", Type: "object", Member: "ComputerConfiguration"})
	cache, err := token.NewCache()
	if err != nil {
		t.Fatal(err)
	}
	calls := []string{}
	sdk := &SDK{Contract: spec, tokenCache: cache, RawSender: func(ctx context.Context, action, endpoint string, payload []byte) ([]byte, error) {
		calls = append(calls, action)
		if action == "StartSandboxInstance" {
			if !strings.Contains(string(payload), `"ClientToken":"unchanged"`) {
				t.Errorf("lost idempotency token: %s", payload)
			}
			return []byte(`{"Response":{"Instance":{"InstanceId":"ssi-test","Status":"RUNNING","AuthMode":"TOKEN","Future":{"N":9007199254740993}},"RequestId":"rid"}}`), nil
		}
		return []byte(`{"Response":{"Token":"cached-token","Future":"kept"}}`), nil
	}}
	for _, payload := range []map[string]any{
		{"Unknown": true}, {"Future": map[string]any{"Unknown": true}}, {"Future": "wrong-type"},
		{"MountOptions": []any{map[string]any{"Unknown": "bad"}}},
	} {
		if _, err := sdk.Call(t.Context(), "StartSandboxInstance", payload); err == nil {
			t.Fatalf("accepted %#v", payload)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("invalid requests sent: %v", calls)
	}
	response, err := sdk.Call(t.Context(), "StartSandboxInstance", map[string]any{"Future": map[string]any{}, "ClientToken": "unchanged"})
	if err != nil {
		t.Fatal(err)
	}
	if response.Object("Instance").Object("Future")["N"] != json.Number("9007199254740993") {
		t.Fatalf("lost response: %#v", response)
	}
	if strings.Join(calls, ",") != "StartSandboxInstance,AcquireSandboxInstanceToken" {
		t.Fatalf("unexpected calls/retry: %v", calls)
	}
	if got, ok := cache.Get("ssi-test"); !ok || got != "cached-token" {
		t.Fatalf("cache: %q %v", got, ok)
	}
	// Malformed successful envelopes must never reach a resource success result.
	for _, body := range []string{`{}`, `{"Response":{}}`, `{"Response":{"Instance":{}}}`} {
		sdk.RawSender = func(context.Context, string, string, []byte) ([]byte, error) { return []byte(body), nil }
		if _, err := sdk.Call(t.Context(), "StartSandboxInstance", map[string]any{}); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	sdk.RawSender = func(ctx context.Context, _ string, _ string, _ []byte) ([]byte, error) { return nil, ctx.Err() }
	_, err = sdk.Call(ctx, "StartSandboxInstance", map[string]any{})
	// Classification may wrap cancellation; it must still be an error.
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}
