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
	catalog, err := apimeta.Get()
	if err != nil {
		t.Fatal(err)
	}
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
	for _, spec := range []*apimeta.Spec{catalog.Spec, apimeta.WorkflowSpec()} {
		for action, a := range spec.Actions {
			t.Run(action, func(t *testing.T) {
				request := requiredMembers(t, spec, a.Input)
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
				if hasID != (spec == catalog.Spec) || (hasID && response.String("RequestId") != "req-test") {
					t.Fatalf("wrong request ID policy: %v", response)
				}
				if value, ok := response["Null"]; !ok || value != nil || response["Extension"] != json.Number("9223372036854775808") || renderJSON(response["Empty"]) != "[]" {
					t.Fatalf("lossy response: %v", response)
				}
			})
		}
	}
}

func requiredMembers(t *testing.T, spec *apimeta.Spec, name string) map[string]any {
	t.Helper()
	request := map[string]any{}
	for _, f := range spec.Object(name).Members {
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
