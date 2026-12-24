package commands

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type sandboxPlane struct {
	err      error
	resource apivalue.Object
}

func (s sandboxPlane) Call(_ context.Context, action string, _ map[string]any) (apivalue.Object, error) {
	if action == "CreateSandboxTool" {
		return apivalue.Object{"ToolId": "sdt-test"}, s.err
	}
	return apivalue.Object{"Instance": apivalue.Object{"InstanceId": "ins-test"}}, s.err
}

func (s sandboxPlane) GetTool(context.Context, string) (apivalue.Object, error) {
	return s.resource, s.err
}

func (s sandboxPlane) GetInstance(context.Context, string) (apivalue.Object, error) {
	return s.resource, s.err
}

func sandboxFailure(t *testing.T, id string, cp sandboxPlane, wait bool) output.Failure {
	t.Helper()
	def := registeredDef(t, id)
	flags := map[string]command.FlagValue{
		"wait": {Name: "wait", Type: command.FlagBool, Bool: wait, Changed: wait},
	}
	set := func(name, value string) {
		flags[name] = command.FlagValue{Name: name, Type: command.FlagString, String: value, Changed: true}
	}
	if id == "tool.create" {
		set("tool-name", "example")
		set("tool-type", "code-interpreter")
		set("network-configuration", `{"NetworkMode":"SANDBOX"}`)
	} else {
		set("tool-id", "sdt-test")
	}
	req := command.Request{Flags: flags}
	outcome := invocation.Run(t.Context(), def, req, invocation.FromDeps(command.Deps{
		ControlPlane: cp, Tools: cp, Instances: cp, Wait: &command.WaitOptions{Timeout: time.Second},
	}))
	raw, err := json.Marshal(outcome.Envelope)
	if err != nil {
		t.Fatal(err)
	}
	var env struct{ Failure *output.Failure }
	if err := json.Unmarshal(raw, &env); err != nil || env.Failure == nil || outcome.ExitCode != output.ExitCodeForKind(env.Failure.Kind) {
		t.Fatalf("exit=%d response=%s", outcome.ExitCode, raw)
	}
	return *env.Failure
}

func TestCloudFailureGuidance(t *testing.T) {
	for _, tc := range []struct {
		code, kind, hint string
		retryable        bool
	}{
		{"LimitExceeded", "conflict", "DescribeQuotaOverview", false},
		{"LimitExceeded.CPU", "conflict", "DescribeQuotaOverview", false},
		{"LimitExceeded.Memory", "conflict", "idle instances", false},
		{"LimitExceeded.SandboxInstance", "conflict", "idle instances", false},
		{"LimitExceeded.Unknown", "conflict", "DescribeQuotaOverview", false},
		{"ResourceInsufficient.SubnetIP", "conflict", "expand the subnet", false},
		{"ResourceInsufficient.AllocatableQuota", "conflict", "DescribeQuotaOverview", false},
		{"AuthFailure.Registry", "auth", "registry credentials", false},
		{"AuthFailure.CLSPushLog", "auth", "CLS write", false},
		{"AuthFailure.UnauthorizedOperation", "auth", "CAM", false},
		{"ResourceNotFound.StorageMount", "not_found", "storage mount name", false},
		{"InvalidParameterValue.Probe", "usage", "thresholds", false},
		{"FailedOperation.ContainerStart", "error", "startup command", false},
		{"InternalError.Backend", "error", "RequestId", true},
		{"RequestLimitExceeded", "rate_limit", "backoff", true},
		{"UnknownService.NewCode", "error", "RequestId", false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			cp := sandboxPlane{err: sdkerrors.NewTencentCloudSDKError(tc.code, "service failure", "req-test")}
			f := sandboxFailure(t, "instance.create", cp, false)
			fix := "agr explain " + tc.code
			if f.Code != tc.code || f.Kind != tc.kind || f.Retryable != tc.retryable || f.Details["RequestId"] != "req-test" ||
				f.Fix != fix || !strings.Contains(f.Hint, fix) || !strings.Contains(f.Hint, tc.hint) ||
				strings.Contains(f.Hint, "agr doctor") || strings.Contains(strings.ToLower(f.Hint), "wait and retry") {
				t.Fatalf("unexpected failure: %+v", f)
			}
		})
	}
}

func TestWaitFailureReasons(t *testing.T) {
	for _, tc := range []struct{ id, status, code, field, reason string }{
		{"tool.create", "ISOLATED", "WAIT_PREEMPTED", "StatusReason", "tool isolated"},
		{"tool.create", "FAILED", "WAIT_FAILED", "StatusReason", "image access denied"},
		{"instance.create", "FAILED", "WAIT_FAILED", "StopReason", "probe returned 404"},
		{"instance.create", "STOPPED", "WAIT_PREEMPTED", "StopReason", "evicted by scheduler"},
	} {
		t.Run(tc.id+"/"+tc.status, func(t *testing.T) {
			cp := sandboxPlane{resource: apivalue.Object{"Status": tc.status, tc.field: tc.reason}}
			f := sandboxFailure(t, tc.id, cp, true)
			if f.Code != tc.code || !strings.Contains(f.Message, tc.reason) || f.Details[tc.field] != tc.reason || f.Details["LastStatus"] != tc.status {
				t.Fatalf("unexpected failure: %+v", f)
			}
		})
	}
}
