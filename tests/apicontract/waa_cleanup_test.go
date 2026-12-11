package apicontract_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil"
)

func scriptedFailedWithDetails(t *testing.T, command, code, kind, requestID string) testutil.CommandResult {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"SchemaVersion": "agr.v1",
		"Command":       command,
		"Status":        "failed",
		"Failure": map[string]any{
			"Code": code, "Kind": kind, "Message": code,
			"Details": map[string]any{"RequestId": requestID},
		},
	})
	if err != nil {
		t.Fatalf("marshal %s failure: %v", command, err)
	}
	return testutil.CommandResult{Args: []string{command}, Stdout: string(body), ExitCode: 1}
}

func TestWAACleanToolUsesCreateOutcome(t *testing.T) {
	const name = "agr-e2e-waa-create-outcome"
	for _, tc := range []struct {
		code, kind     string
		definiteReject bool
	}{
		{code: "FailedOperation.Timeout", kind: "error"},
		{code: "FailedOperation.DependencyUnavailable", kind: "usage"},
		{code: "RequestLimitExceeded", kind: "rate_limit"},
		{code: "RequestLimitExceeded.UinLimitExceeded", kind: "auth"},
		{code: "InternalError", kind: "error"},
		{code: "InternalError.ServiceUnavailable", kind: "server_error"},
		{code: "InvalidParameterValue", kind: "usage", definiteReject: true},
		{code: "AuthFailure", kind: "auth", definiteReject: true},
		{code: "MissingParameter.ToolName", kind: "error", definiteReject: true},
		{code: "UnauthorizedOperation.AccessDenied", kind: "error", definiteReject: true},
	} {
		t.Run(tc.code, func(t *testing.T) {
			failed := scriptedFailedWithDetails(t, "tool.create", tc.code, tc.kind, "req-create")
			envelope, err := envelopeOf(failed)
			if err != nil {
				t.Fatal(err)
			}
			rejected := waaCreateDefinitelyRejected(waaReply{envelope: envelope, exit: failed.ExitCode})
			if rejected != tc.definiteReject {
				t.Fatalf("definite rejection = %t, want %t", rejected, tc.definiteReject)
			}

			var listCalls, deleteCalls int
			runner := &scriptedRunner{respond: func(args []string) testutil.CommandResult {
				switch args[0] + " " + args[1] {
				case "tool list":
					listCalls++
					if listCalls == 1 {
						return scriptedSucceeded(t, "tool.list", map[string]any{"Items": []any{}})
					}
					return scriptedSucceeded(t, "tool.list", map[string]any{"Items": []any{
						map[string]any{"ToolId": "sdt-waa-run", "ToolName": name, "ToolType": "waa"},
					}})
				case "instance list":
					return scriptedSucceeded(t, "instance.list", map[string]any{"Items": []any{}})
				case "tool delete":
					deleteCalls++
					if got := flagValue(t, args, "--request"); got != `{"ToolId":"sdt-waa-run"}` {
						t.Fatalf("tool delete request = %s, want recovered tool ID", got)
					}
					return scriptedSucceeded(t, "tool.delete", map[string]any{"Deleted": 1})
				case "tool get":
					return scriptedFailed(t, "tool.get", "TOOL_NOT_FOUND", "not_found")
				default:
					t.Fatalf("unexpected call %v", args)
					return testutil.CommandResult{}
				}
			}}
			if err := waaCleanToolWithOptions(context.Background(), runner, name, "", !rejected,
				time.Second, time.Millisecond, time.Second, time.Millisecond); err != nil {
				t.Fatalf("waaCleanToolWithOptions: %v", err)
			}
			wantLists, wantDeletes := 2, 1
			if tc.definiteReject {
				wantLists, wantDeletes = 1, 0
			}
			if listCalls != wantLists || deleteCalls != wantDeletes {
				t.Fatalf("tool calls = %d list, %d delete, want %d list, %d delete", listCalls, deleteCalls, wantLists, wantDeletes)
			}
		})
	}
}

type cleanupRunnerFunc func(ctx context.Context, args ...string) testutil.CommandResult

func (run cleanupRunnerFunc) Run(ctx context.Context, args ...string) testutil.CommandResult {
	return run(ctx, args...)
}

func TestWAACleanToolReportsUncertainLookupTimeout(t *testing.T) {
	const lookupWindow = 5 * time.Millisecond
	for _, tc := range []struct {
		name         string
		interval     time.Duration
		blockingCall int
		wantCalls    int
	}{
		{name: "during poll interval", interval: time.Second, wantCalls: 1},
		{name: "during initial query", interval: time.Millisecond, blockingCall: 1, wantCalls: 1},
		{name: "during later query", interval: time.Millisecond, blockingCall: 2, wantCalls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				parent, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				var listCalls int
				runner := cleanupRunnerFunc(func(ctx context.Context, args ...string) testutil.CommandResult {
					if args[0] != "tool" || args[1] != "list" {
						t.Fatalf("unexpected call %v", args)
					}
					listCalls++
					if listCalls == tc.blockingCall {
						<-ctx.Done()
						return testutil.CommandResult{Args: args, ExitCode: -1, Err: ctx.Err()}
					}
					return scriptedSucceeded(t, "tool.list", map[string]any{"Items": []any{}})
				})
				start := time.Now()
				err := waaCleanToolWithOptions(parent, runner, "agr-e2e-waa-missing", "", true,
					lookupWindow, tc.interval, time.Second, time.Millisecond)
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "cleanup unverified") {
					t.Fatalf("error = %v, want cleanup unverified lookup timeout", err)
				}
				if elapsed := time.Since(start); elapsed != lookupWindow || listCalls != tc.wantCalls {
					t.Fatalf("lookup took %s and made %d queries, want %s and %d queries", elapsed, listCalls, lookupWindow, tc.wantCalls)
				}
			})
		})
	}
}

func TestWAACleanToolContinuesAfterInstanceStopFailure(t *testing.T) {
	const (
		name   = "agr-e2e-waa-two-instances"
		toolID = "sdt-waa-two-instances"
		first  = "ins-first"
		second = "ins-second"
	)
	var stoppedSecond, verifiedSecond bool
	runner := &scriptedRunner{respond: func(args []string) testutil.CommandResult {
		switch args[0] + " " + args[1] {
		case "tool list":
			return scriptedSucceeded(t, "tool.list", map[string]any{"Items": []any{
				map[string]any{"ToolId": toolID, "ToolName": name, "ToolType": "waa"},
			}})
		case "instance list":
			return scriptedSucceeded(t, "instance.list", map[string]any{"Items": []any{
				map[string]any{"InstanceId": first, "ToolId": toolID, "Status": "RUNNING"},
				map[string]any{"InstanceId": second, "ToolId": toolID, "Status": "RUNNING"},
			}})
		case "instance delete":
			switch args[2] {
			case first:
				return scriptedFailed(t, "instance.delete", "UnsupportedOperation.SandboxInstance", "error")
			case second:
				stoppedSecond = true
				return scriptedSucceeded(t, "instance.delete", nil)
			}
		case "instance get":
			if args[2] == second && stoppedSecond {
				verifiedSecond = true
				return scriptedSucceeded(t, "instance.get", map[string]any{"InstanceId": second, "Status": "STOPPED"})
			}
		case "tool delete":
			if !verifiedSecond {
				t.Fatal("attempted tool deletion before confirming the second instance stopped")
			}
			return scriptedFailed(t, "tool.delete", "InternalError", "server_error")
		}
		t.Fatalf("unexpected call %v", args)
		return testutil.CommandResult{}
	}}
	err := waaCleanToolWithOptions(context.Background(), runner, name, toolID, false,
		time.Second, time.Millisecond, time.Second, time.Millisecond)
	if !verifiedSecond {
		t.Fatal("second instance was never confirmed STOPPED")
	}
	if err == nil || !strings.Contains(err.Error(), "UnsupportedOperation.SandboxInstance") ||
		!strings.Contains(err.Error(), "InternalError") {
		t.Fatalf("error = %v, want both the first instance stop failure and the tool delete failure", err)
	}
}

func TestWAACleanToolRetriesDeleteWhileInstancesRemain(t *testing.T) {
	const (
		name   = "agr-e2e-waa-in-use"
		toolID = "sdt-waa-in-use"
	)
	var deleteCalls, instanceListCalls, toolGetCalls int
	runner := &scriptedRunner{respond: func(args []string) testutil.CommandResult {
		switch {
		case args[0] == "tool" && args[1] == "list":
			return scriptedSucceeded(t, "tool.list", map[string]any{"Items": []any{
				map[string]any{"ToolId": toolID, "ToolName": name, "ToolType": "waa"},
			}})
		case args[0] == "instance" && args[1] == "list":
			instanceListCalls++
			if instanceListCalls == 1 {
				return scriptedSucceeded(t, "instance.list", map[string]any{"Items": []any{
					map[string]any{"InstanceId": "ins-blocking", "ToolId": toolID},
				}})
			}
			return scriptedSucceeded(t, "instance.list", map[string]any{"Items": []any{}})
		case args[0] == "instance" && args[1] == "delete":
			return scriptedSucceeded(t, "instance.delete", map[string]any{"Deleted": 1})
		case args[0] == "instance" && args[1] == "get":
			return scriptedFailed(t, "instance.get", "INSTANCE_NOT_FOUND", "not_found")
		case args[0] == "tool" && args[1] == "delete":
			deleteCalls++
			if deleteCalls == 1 {
				return scriptedFailedWithDetails(t, "tool.delete", "ResourceInUse.SandboxTool", "conflict", "req-delete")
			}
			return scriptedSucceeded(t, "tool.delete", map[string]any{"Deleted": 1})
		case args[0] == "tool" && args[1] == "get":
			toolGetCalls++
			if toolGetCalls == 1 {
				return scriptedSucceeded(t, "tool.get", map[string]any{"ToolId": toolID, "Status": "DELETING"})
			}
			return scriptedFailed(t, "tool.get", "TOOL_NOT_FOUND", "not_found")
		default:
			t.Fatalf("unexpected call %v", args)
			return testutil.CommandResult{}
		}
	}}
	synctest.Test(t, func(t *testing.T) {
		const interval = time.Millisecond
		start := time.Now()
		if err := waaCleanToolWithOptions(context.Background(), runner, name, "", false,
			time.Second, interval, time.Second, interval); err != nil {
			t.Fatalf("waaCleanToolWithOptions: %v", err)
		}
		if elapsed := time.Since(start); elapsed != 2*interval {
			t.Fatalf("cleanup took %s, want %s for a delete retry and disappearance poll", elapsed, 2*interval)
		}
	})
	if deleteCalls != 2 {
		t.Fatalf("tool delete calls = %d, want a retry after ResourceInUse", deleteCalls)
	}
}

func TestDeleteToolEventuallyCancelsRetryWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		runner := &scriptedRunner{respond: func(args []string) testutil.CommandResult {
			if len(args) < 2 || args[0] != "tool" || args[1] != "delete" {
				t.Fatalf("unexpected call %v", args)
			}
			time.AfterFunc(time.Millisecond, cancel)
			return scriptedFailed(t, "tool.delete", "ResourceInUse.SandboxTool", "conflict")
		}}
		start := time.Now()
		err := deleteToolEventually(ctx, runner, "sdt-waa-in-use")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want canceled retry", err)
		}
		if elapsed := time.Since(start); elapsed != time.Millisecond || len(runner.calls) != 1 {
			t.Fatalf("delete took %s and made %d calls, want 1ms and one call", elapsed, len(runner.calls))
		}
	})
}
