package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/token"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

const (
	remoteCodeFailureFixtureEnv = "AGR_TEST_REMOTE_CODE_FAILURE"
	remoteCodeFixtureInstance   = "ins-code-failure-fixture"
	remoteCodeFixtureDomain     = "code-fixture.invalid"
)

func remoteCodeFailureInvocation(format string) cliInvocation {
	args := commandArgs("instance.code.run", remoteCodeFixtureInstance, "--domain", remoteCodeFixtureDomain, "-o", format)
	if format == "ndjson" {
		args = append(args, "--stream")
	}
	return cliInvocation{
		args:  args,
		env:   append(slices.Clone(fakeCloudCredentials), remoteCodeFailureFixtureEnv+"=1"),
		stdin: strings.NewReader("raise ValueError()\n"),
	}
}

// The child process exercises the SDK response parser against a canned
// data-plane response. The cached token keeps the fixture off the control plane.
func installRemoteCodeFailureFixture(t *testing.T) {
	t.Helper()
	cache, err := token.NewCache()
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.Set(remoteCodeFixtureInstance, "fixture-token"); err != nil {
		t.Fatal(err)
	}
	http.DefaultTransport = remoteCodeFixtureTransport{}
}

type remoteCodeFixtureTransport struct{}

func (remoteCodeFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer func() { _ = req.Body.Close() }()
	}
	if req.Method != http.MethodPost || req.URL.Scheme != "https" || req.URL.Path != "/execute" ||
		!strings.HasSuffix(req.URL.Hostname(), "."+remoteCodeFixtureDomain) {
		return nil, fmt.Errorf("unexpected code failure fixture request %s %s", req.Method, req.URL)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body: io.NopCloser(strings.NewReader(`{"type":"stdout","text":"test output\n"}
{"type":"error","name":"ValueError","value":"fixture exception","traceback":"fixture traceback"}
`)),
	}, nil
}

func TestCodeRunRemoteFailure(t *testing.T) {
	for _, tc := range []struct {
		name, format string
		streamText   bool
	}{
		{name: "json", format: "json"},
		{name: "text", format: "text"},
		{name: "streamed text", format: "text", streamText: true},
		{name: "ndjson", format: "ndjson"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			format := tc.format
			inv := remoteCodeFailureInvocation(format)
			if tc.streamText {
				inv.args = append(inv.args, "--stream")
			}
			exit, stdout, stderr := runObservedCLICapture(t, inv)
			if exit != output.ExitRemoteExecFailed {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", exit, stdout, stderr)
			}
			if format == "text" {
				const wantStderr = "\n--- error ---\nValueError: fixture exception\nfixture traceback\n"
				if stdout != "test output\n" || stderr != wantStderr {
					t.Fatalf("stdout = %q, stderr = %q", stdout, stderr)
				}
				return
			}
			if stderr != "" {
				t.Fatalf("unexpected stderr: %q", stderr)
			}
			decoder := json.NewDecoder(strings.NewReader(stdout))
			if format == "ndjson" {
				for _, eventType := range []string{"started", "stdout"} {
					var event output.NDJSONEvent
					if err := decoder.Decode(&event); err != nil || event.Type != eventType || event.Failure != nil {
						t.Fatalf("want %s event, got %+v (%v): %s", eventType, event, err, stdout)
					}
				}
			}
			var result struct {
				Command string
				Status  string
				Type    string
				Data    struct {
					Error struct{ Name, Value, Traceback string }
				}
				Failure *output.Failure
			}
			if err := decoder.Decode(&result); err != nil {
				t.Fatalf("decode failure: %v: %s", err, stdout)
			}
			if result.Command != "instance.code.run" || (format == "json" && result.Status != "failed") || (format == "ndjson" && result.Type != "failed") {
				t.Fatalf("expected terminal code run failure: %s", stdout)
			}
			if result.Failure == nil || result.Failure.Code != "REMOTE_CODE_FAILED" || result.Failure.Kind != output.KindRemoteExecFailed {
				t.Fatalf("missing structured failure: %s", stdout)
			}
			if e := result.Data.Error; e.Name != "ValueError" || e.Value != "fixture exception" || e.Traceback != "fixture traceback" {
				t.Fatalf("remote exception missing or changed: %s", stdout)
			}
			var extra json.RawMessage
			if err := decoder.Decode(&extra); err != io.EOF {
				t.Fatalf("unexpected output after failure: %q (%v)", extra, err)
			}
		})
	}
}
