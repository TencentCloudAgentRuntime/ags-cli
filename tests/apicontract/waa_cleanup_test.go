package apicontract_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil"
	"github.com/onsi/gomega"
)

const (
	waaTestName = "agr-e2e-waa-cleanup"
	waaTestID   = "sdt-waa-cleanup"
)

type waaScriptStep struct {
	args   []string
	result testutil.CommandResult
}

func waaStep(result testutil.CommandResult, args ...string) waaScriptStep {
	return waaScriptStep{args: append(args, "-o", "json"), result: result}
}

func waaScriptedRunner(t *testing.T, steps []waaScriptStep) *scriptedRunner {
	t.Helper()
	index := 0
	runner := &scriptedRunner{respond: func(args []string) testutil.CommandResult {
		t.Helper()
		if index >= len(steps) {
			t.Fatalf("unexpected CLI call %v after %d steps", args, index)
		}
		step := steps[index]
		index++
		if !slices.Equal(args, step.args) {
			t.Fatalf("call %d = %v, want %v", index, args, step.args)
		}
		return step.result
	}}
	t.Cleanup(func() {
		if index < len(steps) {
			t.Errorf("executed %d of %d CLI calls, next expected %v", index, len(steps), steps[index].args)
		}
	})
	return runner
}

func waaTestTool(status string) map[string]any {
	return map[string]any{"ToolId": waaTestID, "ToolName": waaTestName, "ToolType": "waa", "Status": status}
}

func waaFindStep(result testutil.CommandResult) waaScriptStep {
	return waaStep(result, "tool", "list", "--filters",
		`[{"Name":"tool-name","Values":["`+waaTestName+`"]}]`, "--limit", "100")
}

func waaToolGetStep(result testutil.CommandResult) waaScriptStep {
	return waaStep(result, "tool", "get", waaTestID)
}

func waaToolDeleteStep(result testutil.CommandResult) waaScriptStep {
	return waaStep(result, "tool", "delete", "--request", `{"ToolId":"`+waaTestID+`"}`)
}

func waaInstancesStep(t *testing.T, items ...any) waaScriptStep {
	return waaStep(scriptedSucceeded(t, "instance.list", map[string]any{"Items": append([]any{}, items...)}),
		"instance", "list", "--all", "--tool-id", waaTestID)
}

func waaTestInstance(id, status string) map[string]any {
	return map[string]any{"InstanceId": id, "ToolId": waaTestID, "Status": status}
}

func waaInstanceGetStep(t *testing.T, id, status string) waaScriptStep {
	t.Helper()
	return waaStep(scriptedSucceeded(t, "instance.get", waaTestInstance(id, status)), "instance", "get", id)
}

func waaInstanceDeleteStep(id string, result testutil.CommandResult) waaScriptStep {
	return waaStep(result, "instance", "delete", id, "--wait", "--ignore-not-found")
}

func waaPartialInstanceDelete(id string) testutil.CommandResult {
	return testutil.CommandResult{
		Stdout: fmt.Sprintf(`{"SchemaVersion":"agr.v1","Command":"instance.delete","Status":"partial",`+
			`"Data":{"Deleted":0,"Failed":1,"FailedIds":[%q],"AlreadyAbsent":null},`+
			`"Failure":{"Code":"PARTIAL_DELETE_FAILED","Kind":"partial","Message":"failed to delete one or more instances"}}`, id),
		ExitCode: 1,
	}
}

func waaTestOptions() waaCleanOptions {
	return waaCleanOptions{FindWindow: 20 * time.Millisecond, RemoveWindow: 20 * time.Millisecond, Interval: time.Millisecond}
}

func waaCheckCleanupError(t *testing.T, err error, want ...string) {
	t.Helper()
	if len(want) == 0 {
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		return
	}
	for _, part := range want {
		if err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("error = %v, want it to contain %q", err, part)
		}
	}
}

func TestWAACallOmitsRawDiagnostics(t *testing.T) {
	const secret = "private diagnostics"
	result := testutil.CommandResult{
		Stdout: `{"SchemaVersion":"agr.v1","Command":"tool.get","Status":"failed",` +
			`"Failure":{"Code":"AuthFailure","Kind":"auth","Message":"` + secret + `"}}`,
		Stderr: secret, ExitCode: 1, Err: errors.New(secret),
	}
	runner := waaScriptedRunner(t, []waaScriptStep{waaToolGetStep(result), {
		args:   []string{"tool", "get", waaTestID, "-o", "text"},
		result: testutil.CommandResult{Stdout: waaTestID + " " + secret},
	}})
	failed := waaCall(context.Background(), runner, "tool", "get", waaTestID)
	if err := failed.success(); err == nil || !strings.Contains(err.Error(), "AuthFailure") || strings.Contains(err.Error(), secret) {
		t.Error("expected a sanitized error with the failure code")
	}
	text := waaCall(context.Background(), runner, "tool", "get", waaTestID, "-o", "text")
	if text.exit != 0 || text.problem != nil || strings.Contains(text.summary, secret) {
		t.Error("expected text tool ID validation with a sanitized summary")
	}
}

func TestWAACheckSettingsRedactsMismatchedScript(t *testing.T) {
	const secret = "sensitive-script-placeholder"
	const expectedScript = "expected-script-placeholder"
	for _, tc := range []struct {
		toolID, instanceID, wantID string
	}{
		{toolID: waaTestID, instanceID: "ins-fallback", wantID: waaTestID},
		{instanceID: "ins-fallback", wantID: "ins-fallback"},
	} {
		t.Run(tc.wantID, func(t *testing.T) {
			data := map[string]any{
				"ToolId": tc.toolID, "InstanceId": tc.instanceID,
				"ComputerConfiguration": waaComputer(waaConfig(1280, 720, secret, 30)),
			}
			var failures []string
			g := gomega.NewGomega(func(message string, _ ...int) {
				failures = append(failures, message)
			})
			waaCheckSettings(g, data, waaConfig(1280, 720, expectedScript, 30))
			if len(failures) != 1 {
				t.Fatalf("got %d configuration failures, want 1", len(failures))
			}
			if !strings.Contains(failures[0], "resource "+tc.wantID+" WAA configuration field InitScript") {
				t.Error("configuration failure did not identify the resource and field")
			}
			if strings.Contains(failures[0], secret) || strings.Contains(failures[0], expectedScript) {
				t.Error("configuration failure exposed a script")
			}
		})
	}
}

func TestWAAJSONEqualNormalizesNumbers(t *testing.T) {
	got := map[string]any{"values": []any{json.Number("1280.0"), json.Number("9.007199254740993e15")}}
	if !waaJSONEqual(got, map[string][]int64{"values": {1280, 9007199254740993}}) {
		t.Error("equal JSON numbers with different Go types did not match")
	}
	if waaJSONEqual(got, map[string][]int64{"values": {1280, 9007199254740992}}) {
		t.Error("different JSON numbers matched")
	}
}

func TestWAACleanToolCreateOutcome(t *testing.T) {
	active := waaToolGetStep(scriptedSucceeded(t, "tool.get", waaTestTool("ACTIVE")))
	clean := []waaScriptStep{
		waaFindStep(scriptedSucceeded(t, "tool.list", map[string]any{"Items": []any{}})),
		waaFindStep(scriptedSucceeded(t, "tool.list", map[string]any{"Items": []any{waaTestTool("ACTIVE")}})),
		active,
		waaInstancesStep(t),
		active,
		waaToolDeleteStep(scriptedSucceeded(t, "tool.delete", nil)),
		waaToolGetStep(scriptedFailed(t, "tool.get", "TOOL_NOT_FOUND", "not_found")),
	}
	for _, tc := range []struct {
		name     string
		code     string
		kind     string
		request  string
		rejected bool
	}{
		{name: "invalid parameter", code: "InvalidParameterValue", kind: "usage", request: "req-create", rejected: true},
		{name: "authentication failure", code: "AuthFailure", kind: "auth", request: "req-create", rejected: true},
		{name: "missing parameter", code: "MissingParameter.ToolName", kind: "error", request: "req-create", rejected: true},
		{name: "permission failure", code: "UnauthorizedOperation.AccessDenied", kind: "error", request: "req-create", rejected: true},
		{name: "missing request id", code: "InvalidParameterValue", kind: "usage"},
		{name: "operation timeout", code: "FailedOperation.Timeout", kind: "error", request: "req-create"},
		{name: "operation failure labeled usage", code: "FailedOperation.DependencyUnavailable", kind: "usage", request: "req-create"},
		{name: "rate limit", code: "RequestLimitExceeded", kind: "rate_limit", request: "req-create"},
		{name: "rate limit labeled auth", code: "RequestLimitExceeded.UinLimitExceeded", kind: "auth", request: "req-create"},
		{name: "internal error", code: "InternalError", kind: "error", request: "req-create"},
		{name: "unavailable service", code: "InternalError.ServiceUnavailable", kind: "server_error", request: "req-create"},
		{name: "network failure", code: "NETWORK_ERROR", kind: "network", request: "req-create"},
		{name: "client timeout", code: "TIMEOUT", kind: "timeout", request: "req-create"},
		{name: "empty output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				result := testutil.CommandResult{ExitCode: 1}
				if tc.code != "" {
					body, err := json.Marshal(testutil.Envelope{
						SchemaVersion: "agr.v1", Command: "tool.create", Status: "failed",
						Failure: &testutil.Failure{
							Code: tc.code, Kind: tc.kind, Details: map[string]any{"RequestId": tc.request},
						},
					})
					if err != nil {
						t.Fatal(err)
					}
					result.Stdout = string(body)
				}
				steps := []waaScriptStep{waaStep(result, "tool", "create", "--tool-name", waaTestName)}
				if !tc.rejected {
					steps = append(steps, clean...)
				}
				runner := waaScriptedRunner(t, steps)
				created := waaCall(context.Background(), runner, "tool", "create", "--tool-name", waaTestName)
				rejected := waaCreateDefinitelyRejected(created)
				if rejected != tc.rejected {
					t.Fatalf("definite rejection = %t, want %t", rejected, tc.rejected)
				}
				err := waaCleanTool(context.Background(), runner, waaToolTarget{Name: waaTestName, Rejected: rejected}, waaTestOptions())
				waaCheckCleanupError(t, err)
			})
		})
	}
}

func TestWAACleanToolLocate(t *testing.T) {
	known := waaToolTarget{Name: waaTestName, ID: waaTestID}
	unknown := waaToolTarget{Name: waaTestName}
	activeData := waaTestTool("ACTIVE")
	active := waaToolGetStep(scriptedSucceeded(t, "tool.get", activeData))
	found := waaFindStep(scriptedSucceeded(t, "tool.list", map[string]any{"Items": []any{
		map[string]any{"ToolId": "sdt-other", "ToolName": waaTestName + "-other", "ToolType": "waa"},
		map[string]any{"ToolId": "sdt-other-type", "ToolName": waaTestName, "ToolType": "custom"},
		map[string]any{"ToolName": waaTestName, "ToolType": "waa"},
		activeData,
	}}))
	missing := waaToolGetStep(scriptedFailed(t, "tool.get", "TOOL_NOT_FOUND", "not_found"))
	clean := []waaScriptStep{
		waaInstancesStep(t),
		active,
		waaToolDeleteStep(scriptedSucceeded(t, "tool.delete", nil)),
		missing,
	}
	const script, env = "private script content", "private environment value"
	changedName := waaTestTool("ACTIVE")
	changedName["ToolName"] = "another-tool"
	changedName["ComputerConfiguration"] = map[string]any{
		"WAAConfiguration": map[string]any{"InitScript": map[string]any{"Content": script}},
	}
	changedName["CustomConfiguration"] = map[string]any{"EnvVars": []map[string]string{{"Key": "PRIVATE", "Value": env}}}
	wrongType := waaTestTool("ACTIVE")
	wrongType["ToolType"] = "custom"
	wrongType["ComputerConfiguration"] = changedName["ComputerConfiguration"]
	wrongType["CustomConfiguration"] = changedName["CustomConfiguration"]
	wrongID := waaTestTool("ACTIVE")
	wrongID["ToolId"] = "sdt-replacement"
	noID := waaTestTool("ACTIVE")
	delete(noID, "ToolId")

	for _, tc := range []struct {
		name   string
		target waaToolTarget
		locate []waaScriptStep
		want   []string
	}{
		{
			name: "name lookup retries rate limit", target: unknown,
			locate: []waaScriptStep{waaFindStep(scriptedFailed(t, "tool.list", "RequestLimitExceeded", "rate_limit")), found, active},
		},
		{
			name: "name lookup stops on auth rejection", target: unknown,
			locate: []waaScriptStep{waaFindStep(scriptedFailed(t, "tool.list", "AuthFailure", "auth"))},
			want:   []string{"cleanup unverified: locate tool", "AuthFailure"},
		},
		{
			name: "name lookup refuses multiple candidates", target: unknown,
			locate: []waaScriptStep{waaFindStep(scriptedSucceeded(t, "tool.list", map[string]any{"Items": []any{activeData, wrongID}}))},
			want:   []string{"cleanup unverified: locate tool", "multiple WAA tools", waaTestName},
		},
		{
			name: "listed candidate must become visible by ID", target: unknown,
			locate: []waaScriptStep{found, missing, found, active},
		},
		{
			name: "listed candidate must still match by ID", target: unknown,
			locate: []waaScriptStep{found, waaToolGetStep(scriptedSucceeded(t, "tool.get", wrongID))},
			want:   []string{"cleanup unverified: locate tool", "ownership mismatch", "sdt-replacement"},
		},
		{
			name: "known ID retries until visible without listing", target: known,
			locate: []waaScriptStep{missing, waaToolGetStep(scriptedFailed(t, "tool.get", "InternalError", "server_error")), active},
		},
		{
			name: "known ID refuses an omitted readback ID", target: known,
			locate: []waaScriptStep{waaToolGetStep(scriptedSucceeded(t, "tool.get", noID))},
			want:   []string{"cleanup unverified: locate tool", "ownership mismatch", `got ID=""`},
		},
		{
			name: "known ID stops on permission rejection", target: known,
			locate: []waaScriptStep{waaToolGetStep(scriptedFailed(t, "tool.get", "UnauthorizedOperation.AccessDenied", "error"))},
			want:   []string{"cleanup unverified: locate tool", "UnauthorizedOperation.AccessDenied"},
		},
		{
			name: "known ID refuses changed name", target: known,
			locate: []waaScriptStep{waaToolGetStep(scriptedSucceeded(t, "tool.get", changedName))},
			want: []string{"cleanup unverified: locate tool",
				`expected ID="sdt-waa-cleanup" Name="agr-e2e-waa-cleanup" Type="waa"`,
				`got ID="sdt-waa-cleanup" Name="another-tool" Type="waa"`},
		},
		{
			name: "known ID refuses changed type", target: known,
			locate: []waaScriptStep{waaToolGetStep(scriptedSucceeded(t, "tool.get", wrongType))},
			want: []string{"cleanup unverified: locate tool",
				`expected ID="sdt-waa-cleanup" Name="agr-e2e-waa-cleanup" Type="waa"`,
				`got ID="sdt-waa-cleanup" Name="agr-e2e-waa-cleanup" Type="custom"`},
		},
		{
			name: "known ID refuses replacement ID", target: known,
			locate: []waaScriptStep{waaToolGetStep(scriptedSucceeded(t, "tool.get", wrongID))},
			want:   []string{"cleanup unverified: locate tool", "ownership mismatch", "sdt-replacement"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				steps := tc.locate
				if len(tc.want) == 0 {
					steps = slices.Concat(steps, clean)
				}
				err := waaCleanTool(context.Background(), waaScriptedRunner(t, steps), tc.target, waaTestOptions())
				waaCheckCleanupError(t, err, tc.want...)
				if err != nil && (strings.Contains(err.Error(), script) || strings.Contains(err.Error(), env)) {
					t.Error("cleanup error exposed a sensitive configuration field")
				}
			})
		})
	}
}

func TestWAACleanToolRemove(t *testing.T) {
	const first, second = "ins-first", "ins-second"
	getInstance := func(id, status string) waaScriptStep {
		return waaInstanceGetStep(t, id, status)
	}
	active := waaToolGetStep(scriptedSucceeded(t, "tool.get", waaTestTool("ACTIVE")))
	deleting := waaToolGetStep(scriptedSucceeded(t, "tool.get", waaTestTool("DELETING")))
	gone := waaToolGetStep(scriptedFailed(t, "tool.get", "ResourceNotFound.SandboxTool", "not_found"))
	missing := waaToolGetStep(scriptedFailed(t, "tool.get", "TOOL_NOT_FOUND", "not_found"))
	deleted := waaToolDeleteStep(scriptedSucceeded(t, "tool.delete", nil))
	alreadyGone := waaToolDeleteStep(scriptedFailed(t, "tool.delete", "ResourceNotFound.SandboxTool", "not_found"))
	inUse := waaToolDeleteStep(scriptedFailed(t, "tool.delete", "ResourceInUse.SandboxTool", "conflict"))
	running := getInstance(first, "RUNNING")
	failedStop := waaInstanceDeleteStep(first, waaPartialInstanceDelete(first))
	lostDelete := waaToolDeleteStep(testutil.CommandResult{ExitCode: -1})
	denied := waaToolDeleteStep(scriptedFailed(t, "tool.delete", "UnauthorizedOperation.AccessDenied", "auth"))
	changedTool := waaTestTool("ACTIVE")
	changedTool["ToolType"] = "custom"
	noID := waaTestTool("ACTIVE")
	delete(noID, "ToolId")

	for _, tc := range []struct {
		name    string
		remove  []waaScriptStep
		want    []string
		elapsed time.Duration
	}{
		{
			name: "already stopped instance is only read back",
			remove: []waaScriptStep{
				waaInstancesStep(t, waaTestInstance(first, "STOPPED"), map[string]any{"InstanceId": "ins-other", "ToolId": "sdt-other"},
					map[string]any{"ToolId": waaTestID}),
				getInstance(first, "STOPPED"), getInstance(first, "STOPPED"), active, deleted, gone,
			},
		},
		{
			name: "transient not found triggers delete and an in-use rescan before the tool is visible again",
			remove: []waaScriptStep{
				waaInstancesStep(t), missing, inUse, waaInstancesStep(t), active, deleted, missing,
			},
		},
		{
			name:    "externally deleted tool converges after idempotent delete and independent read",
			remove:  []waaScriptStep{waaInstancesStep(t), missing, alreadyGone, missing},
			elapsed: time.Millisecond,
		},
		{
			name:   "tool already deleting is read back without issuing delete",
			remove: []waaScriptStep{waaInstancesStep(t), deleting, gone},
		},
		{
			name: "continues after one instance fails to stop",
			remove: []waaScriptStep{
				waaInstancesStep(t, waaTestInstance(first, "RUNNING"), waaTestInstance(second, "RUNNING")),
				running, failedStop, running, running, running,
				getInstance(second, "RUNNING"), waaInstanceDeleteStep(second, scriptedSucceeded(t, "instance.delete", nil)),
				getInstance(second, "STOPPED"), active, deleted, gone,
			},
			want: []string{first, "PARTIAL_DELETE_FAILED", "kind=partial", `status "RUNNING"`},
		},
		{
			name: "joins instance error and tool deletion rejection",
			remove: []waaScriptStep{
				waaInstancesStep(t, waaTestInstance(first, "RUNNING")),
				running, failedStop, running, running, running, active, denied,
			},
			want: []string{first, "PARTIAL_DELETE_FAILED", "kind=partial", "cleanup unverified", "UnauthorizedOperation.AccessDenied"},
		},
		{
			name: "in use triggers a new instance sweep",
			remove: []waaScriptStep{
				waaInstancesStep(t, waaTestInstance(first, "RUNNING")),
				running, failedStop, running, running, running, active, inUse,
				waaInstancesStep(t, waaTestInstance(first, "STOPPED")), getInstance(first, "STOPPED"), getInstance(first, "STOPPED"),
				active, deleted, deleting, gone,
			},
		},
		{
			name: "lost delete response is verified by a separate read",
			remove: []waaScriptStep{
				waaInstancesStep(t), active, lostDelete, gone,
			},
		},
		{
			name:   "lost delete response is retried after the tool returns to active",
			remove: []waaScriptStep{waaInstancesStep(t), active, lostDelete, deleting, active, deleted, missing},
		},
		{
			name: "invalid delete envelope is verified by a separate read",
			remove: []waaScriptStep{
				waaInstancesStep(t), active, waaToolDeleteStep(testutil.CommandResult{Stdout: "truncated output"}), gone,
			},
		},
		{
			name: "throttled delete is retried while the tool exists",
			remove: []waaScriptStep{
				waaInstancesStep(t), active, waaToolDeleteStep(scriptedFailed(t, "tool.delete", "RequestLimitExceeded", "rate_limit")),
				active, deleted, gone,
			},
		},
		{
			name: "delete not found still requires independent confirmation",
			remove: []waaScriptStep{
				waaInstancesStep(t), active, waaToolDeleteStep(scriptedFailed(t, "tool.delete", "TOOL_NOT_FOUND", "not_found")),
				deleting, gone,
			},
		},
		{
			name: "accepts only a tool not-found code and kind",
			remove: []waaScriptStep{
				waaInstancesStep(t), active, deleted,
				waaToolGetStep(scriptedFailed(t, "tool.get", "INSTANCE_NOT_FOUND", "not_found")),
				waaToolGetStep(scriptedFailed(t, "tool.get", "TOOL_NOT_FOUND", "network")), gone,
			},
		},
		{
			name: "refuses a tool whose ownership changed after locate",
			remove: []waaScriptStep{
				waaInstancesStep(t), waaToolGetStep(scriptedSucceeded(t, "tool.get", changedTool)),
			},
			want: []string{"cleanup unverified", "ownership mismatch", `Type="custom"`},
		},
		{
			name:   "refuses a tool whose ID is absent after locate",
			remove: []waaScriptStep{waaInstancesStep(t), waaToolGetStep(scriptedSucceeded(t, "tool.get", noID))},
			want:   []string{"cleanup unverified", "ownership mismatch", `got ID=""`},
		},
		{
			name:   "stops on a read permission rejection before delete",
			remove: []waaScriptStep{waaInstancesStep(t), waaToolGetStep(scriptedFailed(t, "tool.get", "AuthFailure", "auth"))},
			want:   []string{"cleanup unverified", "AuthFailure"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				steps := append([]waaScriptStep{active}, tc.remove...)
				opts := waaTestOptions()
				opts.FindWindow = 2500 * time.Microsecond
				start := time.Now()
				err := waaCleanTool(t.Context(), waaScriptedRunner(t, steps),
					waaToolTarget{Name: waaTestName, ID: waaTestID}, opts)
				waaCheckCleanupError(t, err, tc.want...)
				if tc.elapsed != 0 && time.Since(start) != tc.elapsed {
					t.Errorf("cleanup took %s, want %s", time.Since(start), tc.elapsed)
				}
			})
		})
	}
}

func TestWAACleanInstanceReadback(t *testing.T) {
	const id = "ins-owned"
	getFailure := func(code, kind string) waaScriptStep {
		return waaStep(scriptedFailed(t, "instance.get", code, kind), "instance", "get", id)
	}
	running := waaInstanceGetStep(t, id, "RUNNING")
	stopped := waaInstanceGetStep(t, id, "STOPPED")
	missing := getFailure("INSTANCE_NOT_FOUND", "not_found")
	cloudMissing := getFailure("ResourceNotFound.SandboxInstance", "not_found")
	wrongCode := getFailure("TOOL_NOT_FOUND", "not_found")
	wrongKind := getFailure("INSTANCE_NOT_FOUND", "network")
	throttled := getFailure("RequestLimitExceeded", "rate_limit")
	foreign := waaTestInstance(id, "STOPPED")
	foreign["ToolId"] = "sdt-other"
	foreignStopped := waaStep(scriptedSucceeded(t, "instance.get", foreign), "instance", "get", id)
	timedOut := waaInstanceDeleteStep(id, testutil.CommandResult{ExitCode: -1, Err: context.DeadlineExceeded})
	invalid := waaInstanceDeleteStep(id, testutil.CommandResult{Stdout: "truncated output", ExitCode: 1})
	partial := waaInstanceDeleteStep(id, waaPartialInstanceDelete(id))
	succeeded := waaInstanceDeleteStep(id, scriptedSucceeded(t, "instance.delete", map[string]any{
		"Deleted": 1, "Failed": 0, "FailedIds": nil, "AlreadyAbsent": nil,
	}))
	alreadyAbsent := waaInstanceDeleteStep(id, scriptedSucceeded(t, "instance.delete", map[string]any{
		"Deleted": 0, "Failed": 0, "FailedIds": nil, "AlreadyAbsent": []string{id},
	}))
	for _, tc := range []struct {
		name     string
		steps    []waaScriptStep
		want     []string
		deadline bool
	}{
		{
			name:  "initial read retries a rate limit and rejects the wrong not-found code or kind",
			steps: []waaScriptStep{throttled, wrongCode, wrongKind, running, succeeded, stopped},
		},
		{
			name:  "initial not found still deletes an already absent instance and reads it independently",
			steps: []waaScriptStep{missing, alreadyAbsent, cloudMissing},
		},
		{
			name:  "initial transient not found still deletes the instance",
			steps: []waaScriptStep{cloudMissing, succeeded, running, stopped},
		},
		{
			name:  "initial stopped skips delete and retries the independent read",
			steps: []waaScriptStep{stopped, throttled, stopped},
		},
		{
			name:  "initial credential rejection stops before delete",
			steps: []waaScriptStep{getFailure("AuthFailure", "auth")}, want: []string{"AuthFailure"},
		},
		{
			name:  "initial parameter rejection stops before delete",
			steps: []waaScriptStep{getFailure("InvalidParameterValue", "usage")}, want: []string{"InvalidParameterValue"},
		},
		{
			name:  "foreign stopped instance is rejected before delete",
			steps: []waaScriptStep{foreignStopped}, want: []string{"does not belong", waaTestID},
		},
		{
			name:  "initial read deadline retains the last error",
			steps: []waaScriptStep{throttled, throttled, throttled, wrongCode}, want: []string{"TOOL_NOT_FOUND"}, deadline: true,
		},
		{
			name:  "subprocess timeout polls until stopped",
			steps: []waaScriptStep{running, timedOut, running, throttled, stopped},
		},
		{
			name:  "invalid envelope polls until the instance is gone",
			steps: []waaScriptStep{running, invalid, running, wrongCode, missing},
		},
		{
			name:  "successful delete is confirmed stopped",
			steps: []waaScriptStep{running, succeeded, stopped},
		},
		{
			name:  "partial failure polls until stopped",
			steps: []waaScriptStep{running, partial, running, throttled, stopped},
		},
		{
			name:  "partial failure polls until the instance is gone",
			steps: []waaScriptStep{running, partial, wrongKind, wrongCode, cloudMissing},
		},
		{
			name:  "explicit delete denial returns without reading again",
			steps: []waaScriptStep{running, waaInstanceDeleteStep(id, scriptedFailed(t, "instance.delete", "AuthFailure", "auth"))},
			want:  []string{"AuthFailure"},
		},
		{
			name:  "foreign stopped instance is rejected during verification",
			steps: []waaScriptStep{running, succeeded, foreignStopped}, want: []string{"does not belong", waaTestID},
		},
		{
			name:  "subprocess timeout retains the last state at the deadline",
			steps: []waaScriptStep{running, timedOut, running, running, running, running},
			want:  []string{"exit=-1", "invalid agr.v1 envelope", "RUNNING"}, deadline: true,
		},
		{
			name:  "partial failure retains the last read error at the deadline",
			steps: []waaScriptStep{running, partial, running, running, running, throttled},
			want:  []string{"PARTIAL_DELETE_FAILED", "kind=partial", "RequestLimitExceeded"}, deadline: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				opts := waaTestOptions()
				opts.Interval = 6 * time.Millisecond
				start := time.Now()
				err := waaCleanInstanceWithOptions(t.Context(), waaScriptedRunner(t, tc.steps), waaTestID, id, opts)
				waaCheckCleanupError(t, err, tc.want...)
				if tc.deadline && (!errors.Is(err, context.DeadlineExceeded) || time.Since(start) != opts.FindWindow) {
					t.Fatalf("readback returned %v after %s, want a deadline after %s", err, time.Since(start), opts.FindWindow)
				}
			})
		})
	}
}

type waaContextRunner func(context.Context, ...string) testutil.CommandResult

func (run waaContextRunner) Run(ctx context.Context, args ...string) testutil.CommandResult {
	return run(ctx, args...)
}

func TestWAACleanToolDeadlines(t *testing.T) {
	const findWindow = 20 * time.Millisecond
	active := waaToolGetStep(scriptedSucceeded(t, "tool.get", waaTestTool("ACTIVE")))
	deleting := waaToolGetStep(scriptedSucceeded(t, "tool.get", waaTestTool("DELETING")))
	deleted := waaToolDeleteStep(scriptedSucceeded(t, "tool.delete", nil))
	missing := waaToolGetStep(scriptedFailed(t, "tool.get", "TOOL_NOT_FOUND", "not_found"))

	for _, tc := range []struct {
		name      string
		steps     []waaScriptStep
		interval  time.Duration
		blockCall int
		cancelAt  time.Duration
		wantTime  time.Duration
		want      []string
	}{
		{
			name: "known ID never becomes visible", steps: []waaScriptStep{missing, missing, missing},
			interval: 7 * time.Millisecond, wantTime: findWindow, want: []string{"locate tool", "TOOL_NOT_FOUND"},
		},
		{
			name: "lookup deadline interrupts the CLI call", steps: []waaScriptStep{missing, missing},
			interval: time.Millisecond, blockCall: 2, wantTime: findWindow, want: []string{"locate tool"},
		},
		{
			name: "parent cancellation interrupts a lookup call", steps: []waaScriptStep{missing},
			interval: time.Second, blockCall: 1, cancelAt: time.Millisecond, wantTime: time.Millisecond, want: []string{"locate tool"},
		},
		{
			name: "parent cancellation interrupts the retry delay", steps: []waaScriptStep{missing},
			interval: time.Second, cancelAt: time.Millisecond, wantTime: time.Millisecond, want: []string{"locate tool"},
		},
		{
			name: "removal deadline covers the initial instance sweep", steps: []waaScriptStep{active, waaInstancesStep(t)},
			interval: time.Millisecond, blockCall: 2, wantTime: findWindow, want: []string{"remove tool", "list instances"},
		},
		{
			name: "delete after not found still requires independent confirmation",
			steps: []waaScriptStep{active, waaInstancesStep(t), missing,
				waaToolDeleteStep(scriptedFailed(t, "tool.delete", "ResourceNotFound.SandboxTool", "not_found")),
				waaToolGetStep(scriptedFailed(t, "tool.get", "RequestLimitExceeded", "rate_limit")),
			},
			interval: 11 * time.Millisecond, wantTime: findWindow, want: []string{"remove tool", "RequestLimitExceeded"},
		},
		{
			name:     "accepted delete still times out if the tool remains",
			steps:    []waaScriptStep{active, waaInstancesStep(t), active, deleted, deleting},
			interval: 11 * time.Millisecond, wantTime: findWindow, want: []string{"remove tool", "DELETING"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				wantCause := context.DeadlineExceeded
				if tc.cancelAt > 0 {
					timer := time.AfterFunc(tc.cancelAt, cancel)
					defer timer.Stop()
					wantCause = context.Canceled
				}
				runner := waaScriptedRunner(t, tc.steps)
				cli := waaContextRunner(func(ctx context.Context, args ...string) testutil.CommandResult {
					result := runner.Run(ctx, args...)
					if len(runner.calls) == tc.blockCall {
						<-ctx.Done()
						return testutil.CommandResult{ExitCode: -1, Err: ctx.Err()}
					}
					return result
				})
				start := time.Now()
				opts := waaCleanOptions{FindWindow: findWindow, RemoveWindow: findWindow, Interval: tc.interval}
				err := waaCleanTool(ctx, cli, waaToolTarget{Name: waaTestName, ID: waaTestID}, opts)
				waaCheckCleanupError(t, err, append([]string{"cleanup unverified"}, tc.want...)...)
				if !errors.Is(err, wantCause) || time.Since(start) != tc.wantTime {
					t.Fatalf("cleanup returned %v after %s, want %v after %s", err, time.Since(start), wantCause, tc.wantTime)
				}
			})
		})
	}
}
