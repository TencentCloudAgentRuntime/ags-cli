package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func signedServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	cfg := *config.Get()
	transport := http.DefaultTransport
	t.Cleanup(func() {
		*config.Get() = cfg
		http.DefaultTransport = transport
	})
	for _, key := range []string{"secret_id", "secret_key", "region", "cloud_endpoint", "token"} {
		source := config.GetSource(key)
		t.Cleanup(func() { config.SetSource(key, source) })
	}
	http.DefaultTransport = server.Client().Transport
	config.SetCloudEndpoint(strings.TrimPrefix(server.URL, "https://"))
	config.SetSecretID("mock-id")
	config.SetSecretKey("mock-key")
	config.SetToken("mock-session")
	config.SetRegion("ap-guangzhou")
}

// Exercise the real signer and active embedded catalog in each channel build.
// Presence constraints are enforced by commands and the backend. Populate the
// required members here so the test also covers their wire types.
func TestEveryActionUsesSignedJSON(t *testing.T) {
	testchannel.Both(t, testEveryActionUsesSignedJSON)
}

func testEveryActionUsesSignedJSON(t *testing.T) {
	catalog := apimeta.Get()
	var calls atomic.Int32
	signedServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		auth := r.Header.Get("Authorization")
		if r.Method != "POST" || !strings.HasPrefix(auth, "TC3-HMAC-SHA256 Credential=mock-id/") ||
			!strings.Contains(auth, "/ags/tc3_request") || !strings.Contains(auth, "Signature=") ||
			r.Header.Get("X-TC-Timestamp") == "" || r.Header.Get("X-TC-Token") != "mock-session" ||
			r.Header.Get("X-TC-Version") != "2025-09-20" || r.Header.Get("X-TC-Region") != "ap-guangzhou" {
			t.Errorf("incorrect signing headers: %v", r.Header)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || !json.Valid(body) {
			t.Errorf("invalid body: %s (%v)", body, err)
		}
		fmt.Fprintf(w, `{"Response":{"Action":%q,"Sent":%s,"RequestId":"req-test","Instance":{"InstanceId":"ins-test","AuthMode":"NONE"},"Extension":9223372036854775808,"Null":null,"Empty":[]}}`, r.Header.Get("X-TC-Action"), body)
	})
	sdk := &SDK{}
	for _, spec := range []*apimeta.Catalog{catalog, apimeta.WorkflowSpec()} {
		for a := range spec.Actions() {
			action := a.Action
			t.Run(action, func(t *testing.T) {
				request := requiredMembers(t, spec, a.Request)
				before := calls.Load()
				var response apivalue.Object
				response, err := sdk.Call(t.Context(), action, request)
				if err != nil {
					t.Fatal(err)
				}
				if calls.Load() != before+1 || response.String("Action") != action || !reflectJSONEqual(response["Sent"], request) {
					t.Fatalf("calls=%d, response=%v, request=%v", calls.Load()-before, response, request)
				}
				_, hasID := response["RequestId"]
				if hasID != (spec == catalog) || (hasID && response.String("RequestId") != "req-test") {
					t.Fatalf("wrong request ID policy: %v", response)
				}
				if value, ok := response["Null"]; !ok || value != nil || response["Extension"] != json.Number("9223372036854775808") || renderJSON(response["Empty"]) != "[]" {
					t.Fatalf("lossy response: %v", response)
				}
			})
		}
	}
}

func requiredMembers(t *testing.T, spec *apimeta.Catalog, name string) map[string]any {
	t.Helper()
	request := map[string]any{}
	for f := range spec.Members(name) {
		if f.Disabled || !f.Required {
			continue
		}
		switch f.Type {
		case "string", "binary":
			request[f.Name] = "mock"
		case "object":
			request[f.Name] = requiredMembers(t, spec, f.Member)
		case "list", "array":
			request[f.Name] = []any{}
		case "bool":
			request[f.Name] = true
		case "int", "uint", "integer", "int64", "uint64", "float", "double":
			request[f.Name] = 1
		case "string_map":
			request[f.Name] = map[string]string{}
		default:
			t.Fatalf("unknown required field %s.%s (%s)", name, f.Name, f.Type)
		}
	}
	return request
}

func TestSignedErrorsAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	signedServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-TC-Action") == "PauseSandboxInstance" {
			cancel()
			return
		}
		_, _ = io.WriteString(w, `{"Response":{"Error":{"Code":"AuthFailure.InvalidToken","Message":"expired"},"RequestId":"req-denied"}}`)
	})
	sdk := &SDK{}
	_, err := sdk.Call(t.Context(), "DescribeDeployment", map[string]any{"DeploymentId": "dpl-unit"})
	var failure *output.CLIError
	var initErr *InitializationError
	if errors.As(err, &initErr) {
		t.Fatalf("API probe mistaken for initialization failure: %v", err)
	}
	if !errors.As(err, &failure) || failure.Failure.Code != "AuthFailure.InvalidToken" ||
		failure.Failure.Details["RequestId"] != "req-denied" || failure.Failure.Details["Operation"] != "DescribeDeployment" || failure.Failure.Kind != output.KindAuthOrPermission {
		t.Fatalf("lost service error: %#v", failure)
	}
	_, err = sdk.Call(ctx, "PauseSandboxInstance", map[string]any{"InstanceId": "ins-unit"})
	if !errors.Is(err, context.Canceled) || !errors.As(err, &failure) || failure.Failure.Code != "CANCELED" ||
		failure.Failure.Details["Stage"] != "http_request" || failure.Failure.Details["Operation"] != "PauseSandboxInstance" {
		t.Fatalf("lost cancellation: %v (%#v)", err, failure)
	}
}

type cancelOnCloseTransport struct {
	http.RoundTripper
	cancel context.CancelFunc
}

func (tr cancelOnCloseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := tr.RoundTripper.RoundTrip(req)
	if err == nil {
		resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: tr.cancel}
	}
	return resp, err
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelOnClose) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

func TestSDKPreservesServiceErrorOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	signedServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"Response":{"Error":{"Code":"AuthFailure.SignatureFailure","Message":"invalid signature"},"RequestId":"req-auth"}}`)
	})
	http.DefaultTransport = cancelOnCloseTransport{http.DefaultTransport, cancel}
	_, err := (&SDK{}).Call(ctx, "DescribeDeployment", map[string]any{"DeploymentId": "dpl-unit"})
	var cliErr *output.CLIError
	if ctx.Err() == nil || !errors.As(err, &cliErr) || cliErr.ExitCode != output.ExitAuthOrPermission ||
		cliErr.Failure.Code != "AuthFailure.SignatureFailure" || cliErr.Failure.Details["RequestId"] != "req-auth" {
		t.Fatalf("ctx=%v, Call error=%v (%+v)", ctx.Err(), err, cliErr)
	}
}

func TestSDKMissingCredentialsBeforeDispatch(t *testing.T) {
	cfg := config.Get()
	auth := cfg.Auth
	t.Cleanup(func() { cfg.Auth = auth })
	cfg.Auth.SecretID, cfg.Auth.SecretKey = "", ""
	sdk := &SDK{RawSender: func(context.Context, string, string, []byte) ([]byte, error) {
		t.Fatal("sent request without credentials")
		return nil, nil
	}}
	_, err := sdk.Call(t.Context(), "DescribeSandboxInstanceList", map[string]any{"Limit": 1})
	var initErr *InitializationError
	var cliErr *output.CLIError
	if !errors.As(err, &initErr) || !errors.As(err, &cliErr) || cliErr.Failure.Code != "MISSING_CLOUD_CREDENTIALS" {
		t.Fatalf("expected credential initialization error, got %T: %v", err, err)
	}
	for _, key := range []string{"Stage", "Operation", "Endpoint"} {
		if _, ok := cliErr.Failure.Details[key]; ok {
			t.Errorf("preflight failure includes %s: %v", key, cliErr.Failure.Details)
		}
	}
}

func TestStableValidationDoesNotAdvertisePreview(t *testing.T) {
	apimeta.UseChannel(t, apimeta.Stable)
	sdk := &SDK{RawSender: func(context.Context, string, string, []byte) ([]byte, error) {
		t.Fatal("invalid requests must not reach the transport")
		return nil, nil
	}}
	for _, tc := range []struct {
		action  string
		request map[string]any
	}{
		{"CreateHarness", nil},
		{"UnknownAction", nil},
		{"CreateSandboxTool", map[string]any{"LogConfiguration": map[string]any{"ContentFormat": "auto"}}},
		{"CreateSandboxTool", map[string]any{"LogConfiguration": map[string]any{"NoSuchField": "auto"}}},
		{"UpdateSandboxTool", map[string]any{"ToolId": "sdt-1", "LogConfiguration": map[string]any{"ContentFormat": "auto"}}},
		{"UpdateSandboxTool", map[string]any{"ToolId": "sdt-1", "LogConfiguration": map[string]any{"NoSuchField": "auto"}}},
	} {
		_, err := sdk.Call(t.Context(), tc.action, tc.request)
		var cliErr *output.CLIError
		if !errors.As(err, &cliErr) || cliErr.Failure.Code != "INVALID_REQUEST_JSON" || strings.Contains(strings.ToLower(cliErr.Failure.Message+cliErr.Failure.Hint), "preview") {
			t.Errorf("%s %v: %v", tc.action, tc.request, err)
		}
	}
}

func TestIntegerOverflowRejectedBeforeDispatch(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		var calls atomic.Int32
		signedServer(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1) })
		sdk := &SDK{}
		check := func(action string, request map[string]any) {
			t.Helper()
			_, err := sdk.Call(t.Context(), action, request)
			var cliErr *output.CLIError
			if !errors.As(err, &cliErr) || cliErr.Failure.Code != "INVALID_REQUEST_JSON" || calls.Load() != 0 {
				t.Fatalf("%s %v: error=%v requests=%d", action, request, err, calls.Load())
			}
		}
		for _, value := range []json.Number{"9223372036854775808", "-9223372036854775809", "18446744073709551616"} {
			check("DescribeDeploymentList", map[string]any{"Offset": value})
		}
		check("ModifyDeployment", map[string]any{"DeploymentId": "dpl-test", "ScalingConfiguration": map[string]any{"MinInstanceCount": json.Number("9223372036854775808")}})
	})
}

func TestCreateDeploymentResponseError(t *testing.T) {
	for _, tc := range []struct {
		name, errorField string
		wantError        bool
	}{
		{"omitted", "", false},
		{"empty", `"Error":{},`, false},
		{"failure", `"Error":{"Code":"InternalError","Message":"boom"},`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signedServer(t, func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"Response":{%s"Deployment":{"DeploymentId":"dpl-test"},"RequestId":"req-123"}}`, tc.errorField)
			})
			response, err := (&SDK{}).Call(t.Context(), "CreateDeployment", map[string]any{"DeploymentName": "test"})
			if !tc.wantError {
				if err != nil || response.Object("Deployment").String("DeploymentId") != "dpl-test" {
					t.Fatalf("creation lost deployment ID: %v, %v", response, err)
				}
				return
			}
			var cliErr *output.CLIError
			if !errors.As(err, &cliErr) || cliErr.Failure.Code != "InternalError" ||
				cliErr.Failure.Message != "boom" || cliErr.Failure.Details["RequestId"] != "req-123" {
				t.Fatalf("unexpected creation failure: %#v, %v", cliErr, err)
			}
		})
	}
}
