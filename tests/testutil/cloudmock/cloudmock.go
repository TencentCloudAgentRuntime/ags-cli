// Package cloudmock intercepts signed requests in non-parallel CLI tests.
package cloudmock

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
)

type testContext interface {
	Helper()
	Cleanup(func())
	Errorf(string, ...any)
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Install replaces the transport only for the lifetime of the test.
func Install(t testContext, respond func(string, map[string]any) (map[string]any, error)) {
	t.Helper()
	previous := http.DefaultTransport
	id, key := config.GetSecretID(), config.GetSecretKey()
	idSource, keySource := config.GetSource("secret_id"), config.GetSource("secret_key")
	t.Cleanup(func() {
		http.DefaultTransport = previous
		config.SetSecretID(id)
		config.SetSecretKey(key)
		config.SetSource("secret_id", idSource)
		config.SetSource("secret_key", keySource)
	})
	config.SetSecretID("fake")
	config.SetSecretKey("fake")
	http.DefaultTransport = transport(func(req *http.Request) (*http.Response, error) {
		defer func() { _ = req.Body.Close() }()
		var request map[string]any
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			return nil, err
		}
		data, err := respond(req.Header.Get("X-TC-Action"), request)
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(map[string]any{"Response": data})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
}

type OverlayCalls struct{ Starts, Stops int }

func Overlay(t testContext, id string) *OverlayCalls {
	t.Helper()
	calls := &OverlayCalls{}
	Install(t, func(action string, request map[string]any) (map[string]any, error) {
		switch action {
		case "StartSandboxInstance":
			calls.Starts++
			return map[string]any{"Instance": map[string]any{"InstanceId": id}}, nil
		case "StopSandboxInstance":
			calls.Stops++
			if request["InstanceId"] != id {
				t.Errorf("unexpected delete request: %v", request)
			}
			return map[string]any{"RequestId": "rid"}, nil
		default:
			t.Errorf("unexpected overlay action %s", action)
			return nil, fmt.Errorf("unexpected action %s", action)
		}
	})
	return calls
}
