//go:build preview

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/endpoint"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/prompt"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/proxy"
	revisiondiff "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/revision/diff"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/web"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
)

// Preview-only triggers for Invariant A. The stable table in
// schema_failures_trigger_test.go covers the codes both channels share; this
// file registers the codes only the preview build declares (managed harness and
// model-provider workflows plus the ACP data plane).
//
// Two trigger shapes are used, both with no network access:
//
//   - CLI triggers re-execute the real command tree with fake cloud credentials
//     and a closed loopback endpoint (declaredFailureCLITrigger), so local
//     validation codes observe exactly the code the shipped binary reports.
//   - Module triggers build the real workflow module in-process and inject a
//     fake control plane. Data-plane codes (ACP and Web readiness) get a
//     loopback TLS server reached through a test-only transport, mirroring the
//     loopback fixtures the existing preview tests use.
func init() {
	for code, trigger := range previewFailureTriggerTable() {
		previewFailureTriggers[code] = trigger
	}
}

func TestTextOnlyProxyJSONHelp(t *testing.T) {
	for _, args := range [][]string{
		{"help", "harness", "proxy", "-o", "json", "--jq", ".Data.Name"},
		{"harness", "proxy", "--help", "-o", "json", "--jq", ".Data.Name"},
	} {
		exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{args: args})
		if exit != 0 || strings.TrimSpace(stdout) != "harness.proxy" || stderr != "" {
			t.Errorf("agr %v: exit=%d stdout=%q stderr=%q, want the harness.proxy schema", args, exit, stdout, stderr)
		}
	}
}

// previewHarnessArgs is the smallest valid harness create invocation; each
// trigger appends the one input that makes its validation step fail.
func previewHarnessArgs() []string {
	return []string{
		"--name", "agent",
		"--engine", "pi",
		"--engine-version", "1.3.0",
		"--model", "mp-a:hy3",
		"--role-arn", "qcs::cam::uin/1:roleName/invariant",
		"--subnet-id", "subnet-invariant",
		"--security-group-id", "sg-invariant",
	}
}

func previewHarnessCreate(extra ...string) cliInvocation {
	args := append([]string{"harness", "create"}, previewHarnessArgs()...)
	return cliInvocation{args: append(args, extra...), env: fakeCloudCredentials}
}

func previewModelProviderCreate(extra ...string) cliInvocation {
	args := []string{"model-provider", "create", "--name", "provider", "--tokenhub-api-key-id", "key-invariant"}
	return cliInvocation{args: append(args, extra...), env: fakeCloudCredentials}
}

func previewFailureTriggerTable() map[string]failureTrigger {
	return map[string]failureTrigger{
		// ── local validation, observed through the shipped command tree ──────
		"CONFIRMATION_REQUIRED": declaredFailureCLITrigger("harness.delete", cliInvocation{
			args: commandArgs("harness.delete", "hns-invariant"),
			env:  fakeCloudCredentials,
		}),
		"DEFAULT_MODEL_NOT_SELECTED": previewModuleTrigger("harness.create", func(t *testing.T) string {
			return runObservedFailureCode(t, previewHarnessCreate(
				"--model", "mp-b:hy3", "--default-model", "mp-b:other"))
		}),
		"DUPLICATE_FILTER": declaredFailureCLITrigger("harness.list", cliInvocation{
			args: commandArgs("harness.list", "--name", "agent", "--filters", `[{"Name":"harness-name","Values":["other"]}]`),
			env:  fakeCloudCredentials,
		}),
		"DUPLICATE_MCP_NAME": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--mcp", "github=MARKETPLACE/rec-1/rv-1", "--mcp", "github=MARKETPLACE/rec-2/rv-2")),
		"DUPLICATE_MODEL": declaredFailureCLITrigger("model-provider.create", previewModelProviderCreate(
			"--model", "hy3", "--model", "hy3")),
		"DUPLICATE_MODEL_REFERENCE": previewModuleTrigger("harness.create", func(t *testing.T) string {
			return runObservedFailureCode(t, previewHarnessCreate(
				"--model", "mp-b:hy3", "--model", "mp-b:hy3", "--model", "mp-b:hy3-vl"))
		}),
		"DUPLICATE_TAG": declaredFailureCLITrigger("model-provider.create", previewModelProviderCreate(
			"--model", "hy3", "--tags", "env=a", "--tags", "env=b")),
		"FLAG_CONFLICT": declaredFailureCLITrigger("model-provider.create", previewModelProviderCreate(
			"--base-url", "https://llm.example.com/v1")),
		"INVALID_FILE_INPUT": previewModuleTrigger("harness.update", func(t *testing.T) string {
			return runObservedFailureCode(t, cliInvocation{
				args: commandArgs("harness.update", "hns-invariant", "--system-prompt", "@"+missingInputPath),
				env:  fakeCloudCredentials,
			})
		}),
		"INVALID_FILTER": declaredFailureCLITrigger("harness.list", cliInvocation{
			args: commandArgs("harness.list", "--name="),
			env:  fakeCloudCredentials,
		}),
		"INVALID_MCP": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--mcp", "github")),
		"INVALID_MCP_CREDENTIAL": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--mcp", "github=MARKETPLACE/rec-1/rv-1", "--mcp-credential", "github=agc-invariant")),
		"INVALID_MCP_HEADER": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--mcp", "github=MARKETPLACE/rec-1/rv-1", "--mcp-header", "github")),
		"INVALID_MCP_NAME": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--mcp", "bad name=MARKETPLACE/rec-1/rv-1")),
		"INVALID_MODEL": declaredFailureCLITrigger("model-provider.create", previewModelProviderCreate(
			"--model", "", "--model", "hy3")),
		"INVALID_MODEL_REFERENCE": previewModuleTrigger("harness.create", func(t *testing.T) string {
			return runObservedFailureCode(t, previewHarnessCreate("--model", "hy3", "--model", "hy3-vl"))
		}),
		"INVALID_NETWORK_MODE": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--initialize-configuration", `{"SandboxTool":{"RoleArn":"qcs::cam::uin/1:roleName/invariant","NetworkConfiguration":{"NetworkMode":"PUBLIC"}}}`)),
		"INVALID_PROMPT_INPUT": declaredFailureCLITrigger("harness.prompt", cliInvocation{
			args:  commandArgs("harness.prompt", "hns-invariant", "-"),
			stdin: strings.NewReader("   \n"),
			env:   fakeCloudCredentials,
		}),
		"INVALID_POSITIONAL_ARG": declaredFailureCLITrigger("harness.revision.get", cliInvocation{
			// A non-integer revision positional is rejected by the generated
			// integer parser before any control-plane call.
			args: commandArgs("harness.revision.get", "hns-invariant", "not-a-number"),
			env:  fakeCloudCredentials,
		}),
		"INVALID_REGISTRY_REFERENCE": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--skill", "MARKETPLACE/rec-1")),
		"INVALID_REVISION": declaredFailureCLITrigger("harness.revision.get", cliInvocation{
			args: commandArgs("harness.revision.get", "hns-invariant", "0"),
			env:  fakeCloudCredentials,
		}),
		"INVALID_REVISION_REF": declaredFailureCLITrigger("harness.revision.diff", cliInvocation{
			args: commandArgs("harness.revision.diff", "hns-invariant", "bogus", "live"),
			env:  fakeCloudCredentials,
		}),
		"INVALID_SESSION_SPACE": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--session-space-id=")),
		"INVALID_TAG": declaredFailureCLITrigger("harness.list", cliInvocation{
			args: commandArgs("harness.list", "--tag", "env"),
			env:  fakeCloudCredentials,
		}),
		"INVALID_TIMEOUT": declaredFailureCLITrigger("harness.prompt", cliInvocation{
			args: commandArgs("harness.prompt", "hns-invariant", "hello", "--timeout", "soon"),
			env:  fakeCloudCredentials,
		}),
		"INVALID_TOOL_REFERENCE": declaredFailureCLITrigger("harness.tool.get", cliInvocation{
			args: commandArgs("harness.tool.get", "rec-1/rv-1/extra"),
			env:  fakeCloudCredentials,
		}),
		"INVALID_TOOL_TYPE": declaredFailureCLITrigger("harness.tool.list", cliInvocation{
			args: commandArgs("harness.tool.list", "--type", "a2a"),
			env:  fakeCloudCredentials,
		}),
		"MISSING_MODEL": declaredFailureCLITrigger("harness.update", cliInvocation{
			args: commandArgs("harness.update", "hns-invariant", "--model="),
			env:  fakeCloudCredentials,
		}),
		"NETWORK_CONFLICT": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--initialize-configuration", `{"SandboxTool":{"RoleArn":"qcs::cam::uin/1:roleName/invariant","NetworkConfiguration":{"VpcConfig":{"SubnetIds":["subnet-other"]}}}}`)),
		"NOTHING_TO_UPDATE": declaredFailureCLITrigger("harness.update", cliInvocation{
			args: commandArgs("harness.update", "hns-invariant"),
			env:  fakeCloudCredentials,
		}),
		"ROLE_ARN_CONFLICT": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--initialize-configuration", `{"SandboxTool":{"RoleArn":"qcs::cam::uin/1:roleName/other"}}`)),
		"STDIN_CONFLICT": declaredFailureCLITrigger("harness.create", cliInvocation{
			args: append(append([]string{"harness", "create"}, previewHarnessArgs()...), "--request", "-", "--mcp-servers", "-"),
			env:  fakeCloudCredentials,
		}),
		"UNKNOWN_MCP_NAME": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--mcp", "github=MARKETPLACE/rec-1/rv-1", "--mcp-credential", "other=agc-1/user-1/default")),
		"UNUSED_MCP_CREDENTIAL": declaredFailureCLITrigger("harness.create", previewHarnessCreate(
			"--mcp", "github=MARKETPLACE/rec-1/rv-1", "--mcp-credential", "github=agc-1/user-1/default")),
		"WAIT_REQUIRES_PUBLISH": declaredFailureCLITrigger("harness.revision.create", cliInvocation{
			args: commandArgs("harness.revision.create", "hns-invariant", "--wait"),
			env:  fakeCloudCredentials,
		}),

		// ── deployment and revision state, served by a fake control plane ────
		"DEPLOYMENT_NOT_ACTIVE": previewWebTrigger(func(plane *previewHarnessPlane) {
			plane.deployment = apivalue.Object{"DeploymentId": "dpl-preview", "Status": "CREATING"}
		}, nil, previewReadiness(0)),
		"EMPTY_DEPLOYMENT_TOKEN": previewModuleTrigger("harness.endpoint", func(t *testing.T) string {
			withPreviewRegion(t)
			withFakeCloudCredentials(t)
			plane := previewLivePlane()
			plane.token = ""
			return previewModuleFailure(t, t.Context(), endpoint.Module(), command.Deps{ControlPlane: plane, Deployments: plane},
				previewRequest("harness.endpoint", map[string]string{"harness-id": "hns-preview"}, map[string]command.FlagValue{
					"show-token": boolFlagValue("show-token", true),
				}))
		}),
		"HARNESS_NOT_DEPLOYED": previewModuleTrigger("harness.endpoint", func(t *testing.T) string {
			withPreviewRegion(t)
			withFakeCloudCredentials(t)
			plane := previewLivePlane()
			plane.harness["ResourceInfo"] = apivalue.Object{}
			return previewModuleFailure(t, t.Context(), endpoint.Module(), command.Deps{ControlPlane: plane, Deployments: plane},
				previewRequest("harness.endpoint", map[string]string{"harness-id": "hns-preview"}, nil))
		}),
		"HARNESS_NOT_PUBLISHED": previewWebTrigger(func(plane *previewHarnessPlane) {
			plane.revisions = []any{apivalue.Object{"HarnessId": "hns-preview", "Revision": int64(1), "Status": "SUPERSEDED",
				"Spec": apivalue.Object{"HarnessEngine": "dsh"}}}
		}, nil, previewReadiness(0)),
		"HARNESS_WEB_UNSUPPORTED_ENGINE": previewWebTrigger(func(plane *previewHarnessPlane) {
			plane.revisions = []any{apivalue.Object{"HarnessId": "hns-preview", "Revision": int64(1), "Status": "PUBLISHED",
				"Spec": apivalue.Object{"HarnessEngine": "pi"}}}
		}, nil, previewReadiness(0)),
		"REVISION_NOT_FOUND": previewModuleTrigger("harness.revision.diff", func(t *testing.T) string {
			plane := previewLivePlane()
			plane.revisions = []any{apivalue.Object{"HarnessId": "hns-preview", "Revision": int64(1), "Status": "SUPERSEDED",
				"Spec": apivalue.Object{"HarnessEngine": "dsh"}}}
			return previewModuleFailure(t, t.Context(), revisiondiff.Module(), command.Deps{ControlPlane: plane, Deployments: plane},
				previewRequest("harness.revision.diff", map[string]string{
					"harness-id": "hns-preview", "from": "live", "to": "draft",
				}, nil))
		}),

		// ── local listener and browser launch ───────────────────────────────
		"PROXY_BIND_FAILED": previewModuleTrigger("harness.proxy", func(t *testing.T) string {
			occupied, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("occupy a local port: %v", err)
			}
			defer func() { _ = occupied.Close() }()
			port := occupied.Addr().(*net.TCPAddr).Port
			withPreviewRegion(t)
			withFakeCloudCredentials(t)
			return previewModuleFailure(t, t.Context(), proxy.Module(), previewLiveDeps(),
				previewRequest("harness.proxy", map[string]string{"harness-id": "hns-preview"}, map[string]command.FlagValue{
					"port":    {Name: "port", Type: command.FlagInt, Int: port, Changed: true},
					"address": stringFlagValue("address", "127.0.0.1"),
				}))
		}),
		"BROWSER_OPEN_FAILED": previewWebTrigger(nil, func(t *testing.T) {
			// No launcher is on PATH, so the real OpenBrowser reports failure.
			t.Setenv("PATH", t.TempDir())
		}, previewReadiness(http.StatusOK)),
		"WEB_READY_FAILED":  previewWebTrigger(nil, nil, previewReadiness(http.StatusUnauthorized)),
		"WEB_READY_TIMEOUT": previewWebTimeoutTrigger(previewReadiness(http.StatusBadGateway)),
		"CANCELED": previewModuleTrigger("harness.web", func(t *testing.T) string {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			return previewWebFailure(t, ctx, previewLivePlane(), previewReadiness(http.StatusOK), nil)
		}),

		// ── ACP data plane, served by a loopback ACP server ─────────────────
		"ACP_AUTH_FAILED":       previewPromptTrigger(&previewACPBehavior{initializeStatus: http.StatusUnauthorized}, nil),
		"ACP_HTTP_ERROR":        previewPromptTrigger(&previewACPBehavior{initializeStatus: http.StatusInternalServerError}, nil),
		"ACP_UNAVAILABLE":       previewPromptTrigger(&previewACPBehavior{initializeStatus: http.StatusServiceUnavailable}, nil),
		"ACP_UNREACHABLE":       previewPromptTrigger(&previewACPBehavior{unreachable: true}, map[string]command.FlagValue{}),
		"PROMPT_FAILED":         previewPromptTrigger(&previewACPBehavior{promptStatus: http.StatusInternalServerError}, nil),
		"PROMPT_TIMEOUT":        previewPromptTrigger(&previewACPBehavior{stallPrompt: true}, map[string]command.FlagValue{"timeout": stringFlagValue("timeout", previewTimeoutBudget)}),
		"SESSION_CREATE_FAILED": previewPromptTrigger(&previewACPBehavior{newSessionStatus: http.StatusInternalServerError}, nil),
		"SESSION_RESTORE_FAILED": previewPromptTrigger(&previewACPBehavior{restoreStatus: http.StatusInternalServerError},
			map[string]command.FlagValue{"session-id": stringFlagValue("session-id", "sess-preview")}),
	}
}

// ── trigger builders ──────────────────────────────────────────────────────

// previewModuleTrigger wraps an in-process run so the table stays a single
// declaration per code.
func previewModuleTrigger(command string, run func(*testing.T) string) failureTrigger {
	return failureTrigger{command: command, run: run}
}

// previewWebTrigger runs harness.web against a fake control plane and a loopback
// readiness server, so readiness and launch failures need no real data plane.
func previewWebTrigger(edit func(*previewHarnessPlane), setup func(*testing.T), readiness http.Handler) failureTrigger {
	return previewWebTriggerWithFlags(edit, setup, readiness, nil)
}

// previewWebTimeoutTrigger is previewWebTrigger with the deliberately short
// budget an intentional readiness timeout needs.
func previewWebTimeoutTrigger(readiness http.Handler) failureTrigger {
	return previewWebTriggerWithFlags(nil, nil, readiness,
		map[string]command.FlagValue{"timeout": stringFlagValue("timeout", previewTimeoutBudget)})
}

func previewWebTriggerWithFlags(edit func(*previewHarnessPlane), setup func(*testing.T), readiness http.Handler, flags map[string]command.FlagValue) failureTrigger {
	return failureTrigger{command: "harness.web", run: func(t *testing.T) string {
		if setup != nil {
			setup(t)
		}
		plane := previewLivePlane()
		if edit != nil {
			edit(&plane)
		}
		return previewWebFailure(t, t.Context(), plane, readiness, flags)
	}}
}

// previewPromptTrigger runs harness.prompt against a loopback ACP server whose
// behavior selects the data-plane failure under test.
func previewPromptTrigger(behavior *previewACPBehavior, extraFlags map[string]command.FlagValue) failureTrigger {
	return failureTrigger{command: "harness.prompt", run: func(t *testing.T) string {
		server := httptest.NewTLSServer(behavior)
		defer func() {
			server.CloseClientConnections()
			server.Close()
		}()
		withPreviewRegion(t)
		withFakeCloudCredentials(t)
		if behavior.unreachable {
			// Pin the data plane to a closed loopback port; the control plane is
			// in-process, so only the ACP dial fails.
			withPreviewTransport(t, "127.0.0.1:1", server.Certificate())
		} else {
			withPreviewTransport(t, server.Listener.Addr().String(), server.Certificate())
		}
		return previewModuleFailure(t, t.Context(), prompt.Module(), previewLiveDeps(),
			previewRequest("harness.prompt", map[string]string{"harness-id": "hns-preview", "text": "hello"}, extraFlags))
	}}
}

// previewWebFailure runs harness.web with the loopback data plane.
func previewWebFailure(t *testing.T, ctx context.Context, plane previewHarnessPlane, readiness http.Handler, flags map[string]command.FlagValue) string {
	t.Helper()
	server := httptest.NewTLSServer(readiness)
	defer func() {
		server.CloseClientConnections()
		server.Close()
	}()
	withPreviewRegion(t)
	withFakeCloudCredentials(t)
	withPreviewTransport(t, server.Listener.Addr().String(), server.Certificate())
	if flags == nil {
		flags = map[string]command.FlagValue{"timeout": stringFlagValue("timeout", previewReadinessDelay)}
	}
	return previewModuleFailure(t, ctx, web.Module(), command.Deps{ControlPlane: plane, Deployments: plane},
		previewRequest("harness.web", map[string]string{"harness-id": "hns-preview"}, flags))
}

// previewReadinessDelay is the data-plane budget for preview triggers that are
// not themselves about a timeout. It is generous so a slow machine cannot turn a
// deterministic assertion into a flake; only PROMPT_TIMEOUT and WEB_READY_TIMEOUT
// keep a deliberately short budget.
const previewReadinessDelay = "2s"

// previewTimeoutBudget is the short budget reserved for the two triggers whose
// assertion *is* a timeout (PROMPT_TIMEOUT, WEB_READY_TIMEOUT), so they finish
// promptly instead of waiting out a readiness budget.
const previewTimeoutBudget = "100ms"

// previewReadiness answers the native Web readiness probe.
func previewReadiness(status int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
}

// ── in-process module runner ──────────────────────────────────────────────

// previewModuleFailure is runModuleFailure with a caller-supplied context, so a
// trigger can prove that a canceled context produces CANCELED.
func previewModuleFailure(t *testing.T, ctx context.Context, module command.Module, deps command.Deps, req command.Request) string {
	t.Helper()
	if deps.IO == nil {
		deps.IO = &iostreams.IOStreams{In: strings.NewReader(""), Out: io.Discard, ErrOut: io.Discard}
	}
	if deps.Stdin == nil {
		deps.Stdin = deps.IO.In
	}
	runtime, err := module.Build(deps)
	if err != nil {
		t.Fatalf("%s: build module: %v", module.Descriptor.Spec.ID, err)
	}
	result, err := runtime.Handler.Run(ctx, req)
	if err != nil {
		classified := cli.ClassifyCLIError(err)
		if classified == nil || classified.Failure == nil {
			t.Fatalf("%s: error without a failure code: %v", module.Descriptor.Spec.ID, err)
		}
		return classified.Failure.Code
	}
	if result == nil || result.Failure == nil {
		t.Fatalf("%s: handler reported no failure", module.Descriptor.Spec.ID)
	}
	return result.Failure.Code
}

// previewRequest builds a module request with the positional values the handler
// reads; moduleCommandRequest leaves ArgValues empty for generated commands.
func previewRequest(commandID string, positional map[string]string, flags map[string]command.FlagValue) command.Request {
	req := moduleCommandRequest(commandID, nil, flags)
	req.ArgValues = positional
	return req
}

// withPreviewRegion pins the region and domain so data-plane URLs are stable.
func withPreviewRegion(t *testing.T) {
	t.Helper()
	cfg := config.Get()
	previousRegion, previousDomain := cfg.Region, cfg.Domain
	cfg.Region, cfg.Domain = "ap-guangzhou", "tencentags.com"
	t.Cleanup(func() { cfg.Region, cfg.Domain = previousRegion, previousDomain })
}

// withPreviewTransport routes every outbound request to the loopback fixture
// while verifying the fixture's TLS certificate via an explicit cert pool.
func withPreviewTransport(t *testing.T, address string, cert *x509.Certificate) {
	t.Helper()
	roots := x509.NewCertPool()
	if cert != nil {
		roots.AddCert(cert)
	}
	previous := http.DefaultTransport
	http.DefaultTransport = &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, address)
		},
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12},
	}
	t.Cleanup(func() { http.DefaultTransport = previous })
}

// ── fake control plane ────────────────────────────────────────────────────

// previewHarnessPlane serves the Harness reads the preview workflows share and
// the Deployment lookups the data-plane commands need.
type previewHarnessPlane struct {
	harness    apivalue.Object
	revisions  []any
	token      string
	deployment apivalue.Object
}

func previewLivePlane() previewHarnessPlane {
	return previewHarnessPlane{
		harness: apivalue.Object{
			"HarnessId": "hns-preview", "HarnessName": "agent", "Status": "ACTIVE",
			"Spec":         apivalue.Object{"HarnessEngine": "dsh", "SystemPrompt": "draft prompt"},
			"ResourceInfo": apivalue.Object{"ToolId": "sdt-preview", "DeploymentId": "dpl-preview"},
		},
		revisions: []any{apivalue.Object{
			"HarnessId": "hns-preview", "Revision": int64(1), "Status": "PUBLISHED",
			"Spec": apivalue.Object{"HarnessEngine": "dsh"},
		}},
		token:      "preview-deployment-token",
		deployment: apivalue.Object{"DeploymentId": "dpl-preview", "Status": "ACTIVE"},
	}
}

func (p previewHarnessPlane) Call(_ context.Context, action string, _ map[string]any) (apivalue.Object, error) {
	switch action {
	case "DescribeHarness":
		return map[string]any{"Harness": p.harness, "RequestId": "req-preview"}, nil
	case "DescribeHarnessRevisionList":
		return map[string]any{"HarnessRevisionSet": p.revisions, "TotalCount": len(p.revisions), "RequestId": "req-preview"}, nil
	}
	return map[string]any{"RequestId": "req-preview"}, nil
}

func (p previewHarnessPlane) GetDeployment(context.Context, string) (apivalue.Object, error) {
	return p.deployment, nil
}

func (p previewHarnessPlane) GetDeploymentToken(context.Context, string) (apivalue.Object, error) {
	return apivalue.Object{"Token": p.token, "ExpiresAt": "2126-11-14T00:00:00Z"}, nil
}

// ── loopback ACP server ───────────────────────────────────────────────────

// previewACPBehavior selects which step of the ACP handshake fails. It mirrors
// the transport the managed harness image serves: initialize and requests are
// POSTs, responses arrive on per-connection and per-session SSE streams, and
// DELETE closes the connection.
type previewACPBehavior struct {
	initializeStatus int
	newSessionStatus int
	restoreStatus    int
	promptStatus     int
	stallPrompt      bool
	unreachable      bool
}

func (b *previewACPBehavior) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
		return
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var message struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	reply := func(result map[string]any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": result})
	}
	switch message.Method {
	case "initialize":
		if b.initializeStatus != 0 {
			w.WriteHeader(b.initializeStatus)
			return
		}
		w.Header().Set("Acp-Connection-Id", "conn-preview")
		reply(map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}, "authMethods": []any{}})
	case "session/new":
		if b.newSessionStatus != 0 {
			w.WriteHeader(b.newSessionStatus)
			return
		}
		reply(map[string]any{"sessionId": "sess-preview"})
	case "session/load", "session/resume":
		if b.restoreStatus != 0 {
			w.WriteHeader(b.restoreStatus)
			return
		}
		reply(map[string]any{})
	case "session/prompt":
		if b.stallPrompt {
			<-r.Context().Done()
			return
		}
		if b.promptStatus != 0 {
			w.WriteHeader(b.promptStatus)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	default:
		w.WriteHeader(http.StatusAccepted)
	}
}

func init() {
	failureBoundaries = append(failureBoundaries,
		failureBoundary{"harness.create harness.revision.create harness.revision.publish", "WAIT_FAILED WAIT_PREEMPTED WAIT_TIMEOUT", "publish polling, competing revision changes and deadline"},
		failureBoundary{"harness.delete", "WAIT_FAILED WAIT_TIMEOUT", "deletion polling and deadline"},
		failureBoundary{"harness.acp harness.endpoint", "ACP_AUTH_FAILED ACP_HTTP_ERROR ACP_UNAVAILABLE ACP_UNREACHABLE", "shared ACP HTTP handshake and transport failures, exercised through harness.prompt"},
		failureBoundary{"harness.acp harness.prompt harness.proxy harness.web", "HARNESS_NOT_DEPLOYED", "deployment resolution from the remote harness resource"},
		failureBoundary{"harness.web", "EMPTY_DEPLOYMENT_TOKEN", "empty control-plane deployment token"},
		failureBoundary{"harness.proxy", "AFFINITY_DISABLED", "deployment returned without affinity"},
	)
	for pair, args := range map[failurePair][]string{
		{"harness.create", "MISSING_MODEL"}:                       {"--name", "agent", "--engine", "pi", "--engine-version", "1.3.0", "--model="},
		{"harness.create", "DUPLICATE_TAG"}:                       append(previewHarnessArgs(), "--tags", "env=a", "--tags", "env=b"),
		{"harness.create", "INVALID_TAG"}:                         append(previewHarnessArgs(), "--tags", "env"),
		{"harness.create", "INVALID_FILE_INPUT"}:                  append(previewHarnessArgs(), "--system-prompt", "@"+missingInputPath),
		{"harness.create", "FLAG_CONFLICT"}:                       append(previewHarnessArgs(), "--mcp", "x", "--mcp-servers", "[]"),
		{"harness.list", "FLAG_CONFLICT"}:                         {"--name", "n", "--name-like", "n"},
		{"harness.list", "INVALID_PAGINATION"}:                    {"--all", "--limit", "1"},
		{"harness.proxy", "INVALID_ADDRESS"}:                      {"h", "--address", "1.2.3.999"},
		{"harness.proxy", "INVALID_PORT"}:                         {"h", "--port", "99999"},
		{"harness.revision.publish", "INVALID_REVISION"}:          {"h", "0"},
		{"harness.revision.publish", "INVALID_POSITIONAL_ARG"}:    {"h", "bad"},
		{"harness.tool.list", "FLAG_CONFLICT"}:                    {"--compatible-with", "h", "--engine", "pi"},
		{"harness.tool.list", "INVALID_PAGINATION"}:               {"--all", "--limit", "1"},
		{"harness.update", "INVALID_MCP"}:                         {"h", "--mcp", "github"},
		{"harness.update", "DEFAULT_MODEL_NOT_SELECTED"}:          {"h", "--model", "mp-a:hy3", "--default-model", "mp-b:other"},
		{"harness.update", "DUPLICATE_MODEL_REFERENCE"}:           {"h", "--model", "mp-a:hy3", "--model", "mp-a:hy3"},
		{"harness.update", "INVALID_MODEL_REFERENCE"}:             {"h", "--model", "hy3"},
		{"harness.update", "INVALID_REGISTRY_REFERENCE"}:          {"h", "--skill", "MARKETPLACE/rec-1"},
		{"harness.update", "DUPLICATE_TAG"}:                       {"h", "--tags", "env=a", "--tags", "env=b"},
		{"harness.update", "INVALID_TAG"}:                         {"h", "--tags", "env"},
		{"harness.update", "STDIN_CONFLICT"}:                      {"h", "--request", "-", "--mcp-servers", "-"},
		{"harness.update", "DUPLICATE_MCP_NAME"}:                  {"h", "--mcp", "github=MARKETPLACE/rec-1/rv-1", "--mcp", "github=MARKETPLACE/rec-2/rv-2"},
		{"harness.update", "FLAG_CONFLICT"}:                       {"h", "--mcp", "x", "--mcp-servers", "[]"},
		{"harness.update", "INVALID_MCP_CREDENTIAL"}:              {"h", "--mcp", "github=MARKETPLACE/rec-1/rv-1", "--mcp-credential", "github=invalid"},
		{"harness.update", "INVALID_MCP_HEADER"}:                  {"h", "--mcp", "github=MARKETPLACE/rec-1/rv-1", "--mcp-header", "github"},
		{"harness.update", "INVALID_MCP_NAME"}:                    {"h", "--mcp", "bad name=MARKETPLACE/rec-1/rv-1"},
		{"harness.update", "UNKNOWN_MCP_NAME"}:                    {"h", "--mcp", "github=MARKETPLACE/rec-1/rv-1", "--mcp-credential", "other=agc-1/user-1/default"},
		{"harness.update", "UNUSED_MCP_CREDENTIAL"}:               {"h", "--mcp", "github=MARKETPLACE/rec-1/rv-1", "--mcp-credential", "github=agc-1/user-1/default"},
		{"harness.web", "INVALID_TIMEOUT"}:                        {"h", "--timeout", "soon"},
		{"model-provider.create", "INVALID_JSON_FLAG"}:            {"--name", "p", "--tokenhub-api-key-id", "key", "--models", "{"},
		{"model-provider.create", "INVALID_TAG"}:                  {"--name", "p", "--tokenhub-api-key-id", "key", "--model", "hy3", "--tags", "env"},
		{"model-provider.delete", "CONFIRMATION_REQUIRED"}:        {"p"},
		{"model-provider.list", "DUPLICATE_FILTER"}:               {"--name", "a", "--filters", `[{"Name":"model-provider-name","Values":["b"]}]`},
		{"model-provider.list", "FLAG_CONFLICT"}:                  {"--name", "a", "--name-like", "b"},
		{"model-provider.list", "INVALID_FILTER"}:                 {"--name="},
		{"model-provider.list", "INVALID_PAGINATION"}:             {"--all", "--limit", "1"},
		{"model-provider.list", "INVALID_TAG"}:                    {"--tag", "env"},
		{"model-provider.revision.get", "INVALID_REVISION"}:       {"p", "0"},
		{"model-provider.revision.get", "INVALID_POSITIONAL_ARG"}: {"p", "bad"},
		{"model-provider.update", "FLAG_CONFLICT"}:                {"p", "--model", "a", "--models", "[]"},
		{"model-provider.update", "NOTHING_TO_UPDATE"}:            {"p"},
		{"model-provider.update", "DUPLICATE_MODEL"}:              {"p", "--model", "a", "--model", "a"},
		{"model-provider.update", "INVALID_JSON_FLAG"}:            {"p", "--models", "{"},
		{"model-provider.update", "INVALID_MODEL"}:                {"p", "--model=", "--model", "a"},
		{"model-provider.update", "DUPLICATE_TAG"}:                {"p", "--tags", "env=a", "--tags", "env=b"},
		{"model-provider.update", "INVALID_TAG"}:                  {"p", "--tags", "env"},
	} {
		extraFailureArgs[pair] = args
	}
}

func previewLiveDeps() command.Deps {
	plane := previewLivePlane()
	return command.Deps{ControlPlane: plane, Deployments: plane}
}
