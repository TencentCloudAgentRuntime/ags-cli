package cli

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/spf13/cobra"
)

// ExplainData is the machine-readable explanation for one AGR error or exit
// code.
type ExplainData struct {
	Code string `json:"Code"`
	Kind string `json:"Kind"`
	// ExitCode is the default when a failure can return a variable process status.
	ExitCode         int      `json:"ExitCode"`
	ExitCodeVaries   bool     `json:"ExitCodeVaries,omitempty"`
	Retryable        bool     `json:"Retryable"`
	Meaning          string   `json:"Meaning"`
	AffectedCommands []string `json:"AffectedCommands"`
	Fix              []string `json:"Fix"`
	Related          []string `json:"Related"`
}

var explainCmd = &cobra.Command{
	Use:     "explain <CODE|exit-codes>",
	Short:   "Explain an AGR error code or exit codes",
	Example: exampleBlocks("agr explain MISSING_CLOUD_CREDENTIALS", "agr explain exit-codes"),
	Args:    requireOnePositional("code", "Run: agr explain <CODE> or agr explain exit-codes."),
}

func init() {
	explainCmd.RunE = Wrap("explain", explainFn)
	rootCmd.AddCommand(explainCmd)
	registerBuiltinSchemaDescriptor(command.Descriptor{
		Spec: command.Spec{
			ID:           "explain",
			Path:         []string{"explain"},
			Use:          "explain <CODE|exit-codes>",
			Short:        "Explain an AGR error code or exit codes",
			Args:         []command.ArgSpec{{Name: "code", Required: true}},
			SupportsJSON: true,
		},
		Source: command.SourceBuiltin,
	})
}

func explainFn(cmd *cobra.Command, args []string) (*CmdResult, error) {
	code := strings.ToUpper(args[0])
	if strings.EqualFold(args[0], "exit-codes") {
		data := exitCodeTable()
		return OK(data, func(w io.Writer) {
			fmt.Fprintln(w, "0   success")
			fmt.Fprintln(w, "1   error")
			fmt.Fprintln(w, "2   usage")
			fmt.Fprintln(w, "4   auth")
			fmt.Fprintln(w, "255 remote_execution_failed")
		}), nil
	}
	lookupCode := normalizeExplainCode(code)
	data, _ := explainCodeData(lookupCode)
	data.Code = code
	return OK(data, func(w io.Writer) {
		exit := strconv.Itoa(data.ExitCode)
		if data.ExitCodeVaries {
			exit = "varies (" + exit + " default)"
		}
		fmt.Fprintf(w, "%s (kind: %s, exit: %s, retryable: %s)\n\n", data.Code, data.Kind, exit, yesNo(data.Retryable))
		fmt.Fprintln(w, "Meaning:")
		fmt.Fprintf(w, "  %s\n\n", data.Meaning)
		fmt.Fprintln(w, "Affected commands:")
		affected := strings.Join(data.AffectedCommands, ", ")
		if len(data.AffectedCommands) == 0 {
			affected = "(none)"
		}
		fmt.Fprintf(w, "  %s\n\n", affected)
		fmt.Fprintln(w, "Fix:")
		for _, f := range data.Fix {
			fmt.Fprintf(w, "  %s\n", f)
		}
	}), nil
}

func exitCodeTable() map[string]string {
	return map[string]string{"0": "success", "1": "error", "2": "usage", "4": "auth", "255": "remote_execution_failed"}
}

func normalizeExplainCode(code string) string {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "0", "SUCCESS":
		return "SUCCESS"
	case "1", "ERROR":
		return "ERROR"
	case "2", "USAGE":
		return "USAGE"
	case "4", "AUTH":
		return "AUTH"
	case "255", "REMOTE_EXECUTION_FAILED":
		return "REMOTE_EXECUTION_FAILED"
	default:
		return strings.ToUpper(strings.TrimSpace(code))
	}
}

func explainCodeData(code string) (ExplainData, bool) {
	base := ExplainData{Code: code, Related: []string{"agr doctor"}}
	switch code {
	case "SUCCESS":
		base.Kind = output.KindSuccess
		base.ExitCode = output.ExitSuccess
		base.Meaning = "The command completed successfully."
		base.AffectedCommands = allCommandNames()
		base.Fix = []string{"No action needed."}
	case "ERROR":
		base.Kind = output.KindGenericError
		base.ExitCode = output.ExitGenericError
		base.Meaning = "The command failed for a non-usage, non-auth reason."
		base.AffectedCommands = allCommandNames()
		base.Fix = []string{"Inspect Failure.Code, Failure.Kind, and Failure.Hint in -o json output.", "Run: agr doctor"}
	case "INTERNAL_ERROR":
		base.Kind = output.KindGenericError
		base.ExitCode = output.ExitGenericError
		base.Meaning = "The CLI could not classify the error. Optional Stage, Operation, Program, Path, Field or Endpoint details identify the observed boundary. The original cause is available in --debug stderr diagnostics; config parse errors retain safe locations instead of quoting unloaded credentials."
		base.AffectedCommands = allCommandNames()
		base.Fix = []string{"agr doctor", "Rerun with --debug to inspect the redacted error chain on stderr."}
	case "NETWORK_ERROR", "DNS_ERROR":
		base.Kind = output.KindNetwork
		base.ExitCode = output.ExitNetwork
		base.Meaning = "A network operation failed. Mobile tunnel handshake failures report Failure.Details.Stage=websocket_handshake. When available, details include Endpoint, TimeoutMs (the initial budget), HTTPStatus and a RequestId from an allowlisted response header."
		base.AffectedCommands = allCommandNames()
		base.Fix = []string{"Check the endpoint, network, DNS, and access credentials.", "Use --debug for the observed cause. A retry may repeat a business operation; check its outcome first."}
	case "ACP_UNREACHABLE", "ACP_UNAVAILABLE":
		base.Kind = output.KindNetwork
		base.ExitCode = output.ExitNetwork
		base.Retryable = true
		base.Meaning = "The ACP data-plane endpoint did not answer, returned a retryable gateway status, or the connection was interrupted. Gateway responses include HTTPStatus and Operation in Failure.Details, plus the platform-returned PlatformCode and PlatformRequestId when available."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"Check that the Deployment is ACTIVE and the instance is reachable, then retry.", "Use --debug for the observed cause; a retry may start another instance."}
	case "ACP_HTTP_ERROR":
		base.Kind = output.KindNetwork
		base.ExitCode = output.ExitNetwork
		base.Retryable = true
		base.Meaning = "The ACP data-plane endpoint returned a non-2xx HTTP response, such as HTTP 400, 404, or 500."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{
			"Inspect Failure.Details.HTTPStatus and, when present, Failure.Details.PlatformCode to identify the cause before retrying.",
			"Check the endpoint with agr harness endpoint <id> --check.",
		}
	case "TUNNEL_START_FAILED", "TUNNEL_EXITED", "TUNNEL_PROTOCOL_ERROR", "TUNNEL_READY_TIMEOUT":
		base.Kind = output.KindGenericError
		base.ExitCode = output.ExitGenericError
		if code == "TUNNEL_READY_TIMEOUT" {
			base.Kind = output.KindTimeout
		}
		base.Meaning = "The background tunnel could not report readiness. Failure.Details.Stage identifies the observed start, exit, protocol, or wait boundary."
		base.AffectedCommands = []string{"instance.mobile.connect"}
		base.Fix = []string{"Inspect Failure.Details.LogPath when present; --debug includes a redacted tunnel log tail.", "Check the executable, local environment, and tunnel endpoint for the reported stage."}
	case "PORT_IN_USE":
		base.Kind = output.KindUsage
		base.ExitCode = output.ExitUsage
		base.Meaning = "The requested local tunnel port is already in use."
		base.AffectedCommands = []string{"instance.mobile.tunnel", "instance.mobile.connect"}
		base.Fix = []string{"Choose another --port or use --port 0."}
	case "TUNNEL_AUTH_FAILED":
		base.Kind = output.KindAuthOrPermission
		base.ExitCode = output.ExitAuthOrPermission
		base.Meaning = "The tunnel WebSocket handshake received HTTP 401 or 403. Failure.Details includes Endpoint and TimeoutMs when available. RequestId is included when a valid allowlisted response header is available."
		base.AffectedCommands = []string{"instance.mobile.tunnel", "instance.mobile.connect"}
		base.Fix = []string{"Check the tunnel access token and permissions, then reconnect."}
	case "TUNNEL_ERROR":
		base.Kind = output.KindGenericError
		base.ExitCode = output.ExitGenericError
		base.Meaning = "A local tunnel operation failed; the message retains the observed operation and reason."
		base.AffectedCommands = []string{"instance.mobile.tunnel", "instance.mobile.connect"}
		base.Fix = []string{"Inspect the reported operation and use --debug for its underlying cause."}
	case "USAGE":
		base.Kind = output.KindUsage
		base.ExitCode = output.ExitUsage
		base.Meaning = "The command line arguments, flags, or input are invalid."
		base.AffectedCommands = allCommandNames()
		base.Fix = []string{"Run: agr schema -o json", "Review the command help and retry with valid flags or arguments."}
	case "AUTH":
		base.Kind = output.KindAuthOrPermission
		base.ExitCode = output.ExitAuthOrPermission
		base.Meaning = "Tencent Cloud credentials are missing, invalid, or unauthorized."
		base.AffectedCommands = affectedCommands("AUTH_FAILED")
		base.Fix = []string{"agr init --secret-id <id> --secret-key <key>", "agr doctor"}
	case "REMOTE_EXECUTION_FAILED":
		base.Kind = output.KindRemoteExecFailed
		base.ExitCode = output.ExitRemoteExecFailed
		base.Meaning = "255 is the exit code for a remote exception from instance code run and the fallback for remote_execution_failed when no process exit code is forwarded. instance exec and instance mobile adb preserve the remote or ADB process exit code when available."
		base.AffectedCommands = uniqueSorted(append(affectedCommands("REMOTE_CODE_FAILED"), affectedCommands("REMOTE_COMMAND_FAILED")...))
		base.Fix = []string{"For instance code run, inspect Data.Error in JSON output. For exec or adb, inspect Data.ExitCode, Data.Stdout and Data.Stderr when available."}
	case "TOOL_NOT_FOUND":
		base.Kind = output.KindNotFound
		base.ExitCode = output.ExitGenericError
		base.Meaning = "The requested sandbox tool was not found."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"agr tool list", "Verify the tool ID or name is correct and has not been deleted."}
	case "INSTANCE_NOT_FOUND", "NO_ACTIVE_TUNNEL":
		base.Kind = output.KindNotFound
		base.ExitCode = output.ExitGenericError
		base.Meaning = "The requested sandbox instance or local tunnel record does not exist."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"agr instance list", "Use an active InstanceId, or recreate/connect the resource."}
	case "AUTH_FAILED":
		base.Kind = output.KindAuthOrPermission
		base.ExitCode = output.ExitAuthOrPermission
		base.Meaning = "Umbrella explanation for Tencent Cloud authentication and authorization failures (AuthFailure.* and UnauthorizedOperation.*). The CLI reports the original SDK code and never emits AUTH_FAILED."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"agr init --secret-id <id> --secret-key <key>", "agr doctor"}
	case "MISSING_CLOUD_CREDENTIALS":
		base.Kind = output.KindAuthOrPermission
		base.ExitCode = output.ExitAuthOrPermission
		base.ExitCodeVaries = true
		base.Meaning = "Tencent Cloud credentials are missing. The default is kind=auth (exit 4). 'agr init' reports missing credential inputs as kind=usage (exit 2)."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"agr init --secret-id <id> --secret-key <key>", "agr doctor"}
	case "DOCTOR_CHECKS_FAILED":
		base.Kind = output.KindUsage
		base.ExitCode = output.ExitUsage
		base.ExitCodeVaries = true
		base.Meaning = "The default is kind=usage (exit 2) for configuration errors. Doctor reports the first failing check's kind, exit code, and retryability. Missing credentials and rejected authentication or authorization report kind=auth (exit 4). Connectivity transport errors report kind=network (exit 1, retryable). Failure.Details.Check names the check."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = fixForCLIUsageCode(code)
	case "INVALID_USAGE", "JQ_REQUIRES_JSON", "SKELETON_UNSUPPORTED", "CONFLICTING_FLAGS", "CONFLICTING_INPUTS",
		"MISSING_CODE", "MISSING_REQUIRED_INPUT", "INVALID_ENV", "INVALID_PORT", "INVALID_PAGINATION", "INVALID_LOCAL_PATH", "INVALID_ADDRESS",
		"INVALID_SHELL", "INVALID_CLEANUP", "MISSING_SEPARATOR", "MISSING_COMMAND_SEPARATOR", "STDOUT_CONFLICT", "ADB_NOT_FOUND", "UNSUPPORTED_LANGUAGE",
		"MISSING_ACTION", "NDJSON_REQUIRES_STREAM", "STREAM_JSON_CONFLICT", "TTY_REQUIRED", "UNIMPLEMENTED_COMMAND",
		"CONFIG_EXISTS", "CONFIG_INIT_FAILED",
		"INVALID_REQUEST_INPUT", "INVALID_IDLE_TTL":
		base.Kind = output.KindUsage
		base.ExitCode = output.ExitUsage
		base.Meaning = meaningForCLIUsageCode(code)
		base.AffectedCommands = affectedCommands(code)
		base.Fix = fixForCLIUsageCode(code)
	case "PARTIAL_DELETE_FAILED":
		// A bulk delete that failed for some ids is a partial business result,
		// not a usage error: the invocation itself was valid.
		base.Kind = output.KindPartialSuccess
		base.ExitCode = output.ExitGenericError
		base.Meaning = meaningForCLIUsageCode(code)
		base.AffectedCommands = affectedCommands(code)
		base.Fix = fixForCLIUsageCode(code)
	case "UNKNOWN_REQUEST_FIELD", "REQUEST_FLAG_CONFLICT", "REQUEST_ARG_CONFLICT", "INVALID_JQ_EXPRESSION", "INVALID_JSON_FLAG", "INVALID_REQUEST_JSON", "MISSING_REQUIRED_FLAG", "MISSING_REQUIRED_ARG":
		base.Kind = output.KindUsage
		base.ExitCode = output.ExitUsage
		base.Meaning = "The command line arguments or input JSON are invalid."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"agr schema -o json", "Review the command help and retry with valid flags or request fields."}
	case "INVALID_CONFIG", "INVALID_CONFIG_KEY", "CONFIG_WRITE_FAILED":
		base.Kind = output.KindUsage
		base.ExitCode = output.ExitUsage
		base.Meaning = "The local CLI configuration is invalid or could not be updated."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"agr config show -o json", "Review the config key, value, and local file permissions before retrying."}
	case "MISSING_INSTANCE":
		base.Kind = output.KindUsage
		base.ExitCode = output.ExitUsage
		base.Meaning = "A required sandbox instance id was not provided."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"Provide an instance id, or add --create-temp-instance where supported.", "agr schema instance.code.run -o json"}
	case "INVALID_TOOL":
		base.Kind = output.KindUsage
		base.ExitCode = output.ExitUsage
		base.Meaning = "The referenced tool selection is invalid or incomplete."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"Provide a valid --tool-name or --tool-id.", "agr tool list -o json"}
	case "CLIENT_TOKEN_CONFLICT":
		base.Kind = output.KindConflict
		base.ExitCode = output.ExitGenericError
		base.Meaning = "The client token has already been used to create a resource."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"Use a new --client-token for a new resource, or recover the original resource from your local record."}
	case "REMOTE_CODE_FAILED":
		base.Kind = output.KindRemoteExecFailed
		base.ExitCode = output.ExitRemoteExecFailed
		base.Meaning = "instance code run exits 255 when the sandbox reports a remote exception. The exception is available in Data.Error in JSON output."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"Inspect Data.Error in -o json output for the exception and traceback."}
	case "REMOTE_COMMAND_FAILED":
		base.Kind = output.KindRemoteExecFailed
		base.ExitCode = output.ExitRemoteExecFailed
		base.ExitCodeVaries = true
		base.Meaning = "The process exit code depends on the command. instance exec and instance mobile adb preserve the remote or ADB process exit code. ExitCode 255 is the remote_execution_failed fallback when no process exit code is forwarded."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"Use the actual process exit code from the shell or Data.ExitCode in structured output. Inspect Data.Stdout and Data.Stderr when available."}
	case "TIMEOUT":
		base.Kind = output.KindTimeout
		base.ExitCode = output.ExitTimeout
		base.Retryable = true
		base.Meaning = "The command deadline expired before the operation finished. Classified from context.DeadlineExceeded, so the outcome of an interrupted business operation may be unknown."
		base.AffectedCommands = allCommandNames()
		base.Fix = []string{"Check the operation outcome first: list or get the target resource, because a retry may repeat a mutation that already applied.", "If the operation did not finish, rerun the same command after a brief wait.", "Raise the documented timeout flags if the operation legitimately needs longer."}
	case "WAIT_TIMEOUT", "PROMPT_TIMEOUT", "WEB_READY_TIMEOUT":
		base.Kind = output.KindTimeout
		base.ExitCode = output.ExitTimeout
		base.Retryable = code == "WAIT_TIMEOUT"
		base.Meaning = meaningForLocalFailure(code)
		base.AffectedCommands = affectedCommands(code)
		base.Fix = fixForLocalFailure(code)
	case "CANCELED":
		base.Kind = output.KindGenericError
		base.ExitCode = output.ExitGenericError
		base.Meaning = "The command was canceled, for example by Ctrl+C or a canceled context. Any remote operation that had started may still finish."
		base.AffectedCommands = allCommandNames()
		base.Fix = []string{"Run the command again if the cancellation was unexpected.", "In JSON output, check Failure.Details for any operation context recorded before cancellation."}
	case "COMMAND_FAILED":
		base.Kind = output.KindGenericError
		base.ExitCode = output.ExitGenericError
		base.ExitCodeVaries = true
		base.Meaning = "The standalone command-tree builder received a nonzero handler exit with no classified failure and preserved the original exit code. ExitCode 1 is the default for kind=error."
		base.AffectedCommands = append([]string{}, affectedCommands(code)...)
		base.Fix = []string{"Inspect the command's stderr and actual exit status.", "Rerun with --debug to inspect the redacted error chain."}
	case "UPDATE_CHECK_FAILED", "WAIT_FAILED", "EMPTY_DEPLOYMENT_TOKEN", "BROWSER_OPEN_FAILED",
		"PROMPT_FAILED", "SESSION_CREATE_FAILED", "SESSION_RESTORE_FAILED", "DATA_PLANE_SESSION_ERROR":
		base.Kind = output.KindGenericError
		base.ExitCode = output.ExitGenericError
		base.Meaning = meaningForLocalFailure(code)
		base.AffectedCommands = affectedCommands(code)
		base.Fix = fixForLocalFailure(code)
	case "WAIT_PREEMPTED", "DEPLOYMENT_NOT_ACTIVE", "HARNESS_NOT_DEPLOYED", "HARNESS_NOT_PUBLISHED",
		"HARNESS_WEB_UNSUPPORTED_ENGINE":
		base.Kind = output.KindConflict
		base.ExitCode = output.ExitConflict
		base.Meaning = meaningForLocalFailure(code)
		base.AffectedCommands = affectedCommands(code)
		base.Fix = fixForLocalFailure(code)
	case "ACP_AUTH_FAILED":
		base.Kind = output.KindAuthOrPermission
		base.ExitCode = output.ExitAuthOrPermission
		base.Meaning = "The Deployment token was rejected by the ACP data plane (HTTP 401 or 403)."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"Check AcquireDeploymentToken permission and the data-plane domain, then retry.", "Run: agr doctor"}
	case "WEB_READY_FAILED":
		base.Kind = output.KindNetwork
		base.ExitCode = output.ExitNetwork
		base.ExitCodeVaries = true
		base.Meaning = "The native Web console did not answer readiness with HTTP 200, or the readiness request failed. Failure.Details carries the observed HTTPStatus when one was received. HTTP 401 or 403 reports kind=auth (exit 4); every other readiness failure reports kind=network (exit 1)."
		base.AffectedCommands = affectedCommands(code)
		base.Fix = []string{"Check Deployment and instance health, then retry 'agr harness web'.", "Use --no-open to print the URL without the readiness wait."}
	case "PROVIDER_NOT_FOUND", "IDENTITY_NOT_FOUND", "REVISION_NOT_FOUND":
		base.Kind = output.KindNotFound
		base.ExitCode = output.ExitNotFound
		base.Meaning = meaningForLocalFailure(code)
		base.AffectedCommands = affectedCommands(code)
		base.Fix = fixForLocalFailure(code)
	case "UNSUPPORTED_OUTPUT":
		base.Kind = output.KindUsage
		base.ExitCode = output.ExitUsage
		base.Meaning = "The requested output mode is not supported by this command."
		base.AffectedCommands = uniqueSorted(append(commandsWithoutJSONOutput(), affectedCommands(code)...))
		base.Fix = []string{"Use -o text, or -o ndjson/--stream where the command streams events.", "Run: agr schema <command> -o json"}
	case "INVALID_POSITIONAL_ARG", "INVALID_FILE_INPUT", "INVALID_FILTER", "DUPLICATE_FILTER",
		"INVALID_TAG", "DUPLICATE_TAG", "FLAG_CONFLICT", "STDIN_CONFLICT", "PROXY_BIND_FAILED",
		"CONFIRMATION_REQUIRED", "NO_UPDATE_FIELDS", "NOTHING_TO_UPDATE", "INVALID_SECRET", "MISSING_SECRET",
		"AFFINITY_DISABLED", "DEBUG_MOUNT_CONFLICT", "DEBUG_ROLE_ARN_REQUIRED", "WAIT_REQUIRES_PUBLISH",
		"INVALID_REVISION", "INVALID_REVISION_REF", "INVALID_TOOL_REFERENCE", "INVALID_TOOL_TYPE",
		"INVALID_PROMPT_INPUT", "INVALID_TIMEOUT", "DEFAULT_MODEL_NOT_SELECTED", "DUPLICATE_MODEL",
		"DUPLICATE_MODEL_REFERENCE", "INVALID_MODEL", "INVALID_MODEL_REFERENCE", "INVALID_REGISTRY_REFERENCE",
		"MISSING_MODEL", "INVALID_NETWORK_MODE", "NETWORK_CONFLICT", "ROLE_ARN_CONFLICT",
		"INVALID_SESSION_SPACE", "DUPLICATE_MCP_NAME", "INVALID_MCP", "INVALID_MCP_CREDENTIAL",
		"INVALID_MCP_HEADER", "INVALID_MCP_NAME", "UNKNOWN_MCP_NAME", "UNUSED_MCP_CREDENTIAL":
		base.Kind = output.KindUsage
		base.ExitCode = output.ExitUsage
		base.Meaning = meaningForLocalFailure(code)
		base.AffectedCommands = affectedCommands(code)
		base.Fix = fixForLocalFailure(code)
	default:
		// Prefix-match common Tencent Cloud SDK error code families
		switch {
		case strings.HasPrefix(code, "DATA_PLANE_"):
			base.Kind = output.KindGenericError
			base.ExitCode = output.ExitGenericError
			base.Meaning = "The data-plane PTY session failed inside the sandbox. The suffix is the observed connect error code."
			base.AffectedCommands = affectedCommands("DATA_PLANE_SESSION_ERROR")
			base.Fix = []string{"Rerun with --debug and share stderr diagnostics if it persists.", "Verify the instance is RUNNING and the requested user exists."}
		case strings.HasPrefix(code, "AUTHFAILURE") || strings.HasPrefix(code, "UNAUTHORIZEDOPERATION"):
			base.Kind = output.KindAuthOrPermission
			base.ExitCode = output.ExitAuthOrPermission
			base.Meaning = "Authentication or authorization failed at the Tencent Cloud API level."
			base.AffectedCommands = affectedCommands("AUTH_FAILED")
			base.Fix = []string{"Check your credentials (TENCENTCLOUD_SECRET_ID/TENCENTCLOUD_SECRET_KEY).", "Verify your account has AGS permissions.", "agr doctor"}
		case strings.HasPrefix(code, "RESOURCENOTFOUND.SANDBOXTOOL"):
			base.Kind = output.KindNotFound
			base.ExitCode = output.ExitGenericError
			base.Meaning = "The requested sandbox tool was not found on the server."
			base.AffectedCommands = []string{"tool.get", "tool.delete", "tool.update", "instance.create"}
			base.Fix = []string{"agr tool list", "Verify the tool ID is correct and the tool has not been deleted."}
		case strings.HasPrefix(code, "RESOURCENOTFOUND.SANDBOXINSTANCE"):
			base.Kind = output.KindNotFound
			base.ExitCode = output.ExitGenericError
			base.Meaning = "The requested sandbox instance was not found on the server."
			base.AffectedCommands = affectedCommands("INSTANCE_NOT_FOUND")
			base.Fix = []string{"agr instance list", "Verify the instance ID is correct and the instance has not been deleted."}
		case strings.HasPrefix(code, "RESOURCENOTFOUND"):
			base.Kind = output.KindNotFound
			base.ExitCode = output.ExitGenericError
			base.Meaning = "The requested resource was not found on the server."
			base.AffectedCommands = []string{}
			base.Fix = []string{"Verify the resource ID is correct and the resource has not been deleted.", "Use the matching list command for that resource type."}
		case strings.HasPrefix(code, "LIMITEXCEEDED") || code == "REQUESTLIMITEXCEEDED" || strings.HasPrefix(code, "RESOURCEINSUFFICIENT"):
			base.Kind = output.KindRateLimit
			base.ExitCode = output.ExitGenericError
			base.Retryable = true
			base.Meaning = "A rate limit or resource quota has been exceeded."
			base.AffectedCommands = []string{"instance.create", "tool.create", "apikey.create"}
			base.Fix = []string{"Wait briefly and retry.", "Check your account quotas in the Tencent Cloud console."}
		case strings.HasPrefix(code, "INVALIDPARAMETER") || strings.HasPrefix(code, "MISSINGPARAMETER") || strings.HasPrefix(code, "INVALIDPARAMETERVALUE"):
			base.Kind = output.KindUsage
			base.ExitCode = output.ExitUsage
			base.Meaning = "One or more request parameters are invalid or missing."
			base.AffectedCommands = []string{}
			base.Fix = []string{"Check the command flags or --request payload.", "agr schema <command> -o json"}
		case code == "CLIENTERROR.NETWORKERROR":
			base.Kind = output.KindNetwork
			base.ExitCode = output.ExitNetwork
			base.Meaning = "The CLI received no Tencent Cloud API response, for example because DNS failed, the connection was refused or the request timed out. Failure.Details includes Stage=http_request, Operation and Endpoint when available."
			base.AffectedCommands = []string{}
			base.Fix = []string{"Check network connectivity, proxy settings and cloud_endpoint (AGR_CLOUD_ENDPOINT).", "agr doctor", "The request may have reached the service; check the operation's outcome before retrying."}
		default:
			base.Kind = output.KindGenericError
			base.ExitCode = output.ExitGenericError
			base.Meaning = fmt.Sprintf("Unknown error code. '%s' is not registered in AGR CLI — it may be a server-side error from the Tencent Cloud AGS API.", code)
			base.AffectedCommands = []string{}
			base.Fix = []string{"agr doctor", "Check the Tencent Cloud AGS API documentation for this error code."}
		}
	}
	return base, true
}

func affectedCommands(code string) []string {
	var out []string
	// getAllSchemas only covers registered seeds, so commands attached solely
	// through the command tree (for example update) would be missed.
	for _, s := range buildSchemaCatalog(rootCmd).Ordered {
		if code == "AUTH_FAILED" && s.RequiresAuth {
			out = append(out, s.Name)
			continue
		}
		for _, f := range s.Failures {
			if f == code || (code == "INSTANCE_NOT_FOUND" && f == "MISSING_INSTANCE") {
				out = append(out, s.Name)
			}
		}
	}
	return uniqueSorted(out)
}

func allCommandNames() []string {
	schemas := buildSchemaCatalog(rootCmd).Ordered
	out := make([]string, 0, len(schemas))
	for _, s := range schemas {
		if s.Kind != "command" {
			continue
		}
		out = append(out, s.Name)
	}
	return uniqueSorted(out)
}

// commandsWithoutJSONOutput lists commands that reject -o json, including
// commands that support -o ndjson.
func commandsWithoutJSONOutput() []string {
	schemas := buildSchemaCatalog(rootCmd).Ordered
	out := make([]string, 0, len(schemas))
	for _, s := range schemas {
		if s.Kind != "command" || s.SupportsJson {
			continue
		}
		out = append(out, s.Name)
	}
	return uniqueSorted(out)
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func uniqueSorted(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	slices.Sort(out)
	return out
}

func meaningForCLIUsageCode(code string) string {
	switch code {
	case "CONFIG_EXISTS":
		return "The local AGR config file already exists and init was asked to create it again."
	case "CONFIG_INIT_FAILED":
		return "The CLI could not determine, create, read, or write the local configuration file."
	case "INVALID_SHELL":
		return "The requested shell is not supported for completion generation."
	case "JQ_REQUIRES_JSON":
		return "--jq was used without an explicit -o json output mode."
	case "SKELETON_UNSUPPORTED":
		return "--generate-skeleton was used on a command that does not accept request bodies."
	case "NDJSON_REQUIRES_STREAM":
		return "ndjson output was requested without a supported streaming command."
	case "STREAM_JSON_CONFLICT":
		return "--stream was used together with -o json, which is not supported."
	case "TTY_REQUIRED":
		return "The command requires an interactive TTY terminal."
	case "INVALID_ADDRESS":
		return "The requested local bind address is invalid."
	case "INVALID_PAGINATION":
		return "One or more pagination flags are invalid, or --all needs more pages than allowed by Failure.Details.MaxPages."
	case "INVALID_PORT":
		return "The requested port or port specification is invalid."
	case "INVALID_LOCAL_PATH":
		return "The referenced local file path is missing, unreadable, or not writable."
	case "STDOUT_CONFLICT":
		return "The chosen file download destination conflicts with stdout streaming."
	case "INVALID_ENV":
		return "One or more environment variables are not in KEY=VALUE format."
	case "MISSING_CODE":
		return "No code input was provided to a code execution command."
	case "UNSUPPORTED_LANGUAGE":
		return "The selected execution language is not supported."
	case "MISSING_REQUIRED_INPUT":
		return "A required input or complete input combination is missing or empty."
	case "CONFLICTING_INPUTS":
		return "Mutually exclusive inputs or input combinations were provided together."
	case "ADB_NOT_FOUND":
		return "The adb binary was not found on the local machine."
	case "MISSING_SEPARATOR":
		return "The mobile adb command is missing the required -- separator before adb arguments."
	case "MISSING_COMMAND_SEPARATOR":
		return "The instance exec command is missing the remote command after the required -- separator."
	case "MISSING_ACTION":
		return "agr api call was invoked without the required API action name."
	case "CONFLICTING_FLAGS":
		return "The provided combination of flags is mutually incompatible."
	case "INVALID_CLEANUP":
		return "The cleanup policy for a temporary instance is invalid."
	case "UNIMPLEMENTED_COMMAND":
		return "A generated command exists in the command tree but does not have an implementation hook."
	case "PARTIAL_DELETE_FAILED":
		return "A bulk delete completed partially and one or more resources failed to delete."
	case "TOOL_NOT_FOUND":
		return "The referenced sandbox tool does not exist."
	case "INVALID_REQUEST_INPUT":
		return "A request flag value is invalid, the request input could not be read, or the input has an unexpected shape."
	case "INVALID_IDLE_TTL":
		return "The idle TTL is not a positive integer followed by a single unit: m, h, or d."
	default:
		return "The command line arguments are invalid for the requested command."
	}
}

func fixForCLIUsageCode(code string) []string {
	switch code {
	case "CONFIG_EXISTS":
		return []string{"Rerun with --overwrite if replacing the local config is intended.", "agr config path"}
	case "CONFIG_INIT_FAILED":
		return []string{"Check the config file path, HOME, and local file permissions.", "agr config path"}
	case "DOCTOR_CHECKS_FAILED":
		return []string{"Review the failed doctor check details and fix them before retrying.", "agr doctor"}
	case "INVALID_SHELL":
		return []string{"Use one of: bash, zsh, fish, powershell."}
	case "JQ_REQUIRES_JSON":
		return []string{"Add -o json, for example: agr status -o json --jq '.Data'."}
	case "SKELETON_UNSUPPORTED":
		return []string{"Use --generate-skeleton only on request-based commands.", "agr schema -o json"}
	case "NDJSON_REQUIRES_STREAM":
		return []string{"Use -o json for a single envelope, or add --stream on a supported streaming command."}
	case "STREAM_JSON_CONFLICT":
		return []string{"Use -o ndjson for machine-readable stream events, or remove --stream to get a JSON envelope."}
	case "TTY_REQUIRED":
		return []string{"Run the command from an interactive terminal."}
	case "INVALID_ADDRESS":
		return []string{"Use localhost, 127.0.0.1, ::1, or another valid IP address."}
	case "INVALID_PAGINATION":
		return []string{
			"Use non-negative values for --offset and --limit.",
			"If --all exceeds Failure.Details.MaxPages, narrow the query with filters or paginate manually with --offset and --limit.",
		}
	case "INVALID_PORT":
		return []string{"Provide ports in the range 1-65535."}
	case "INVALID_LOCAL_PATH":
		return []string{"Verify the local file path exists and has the required read/write permissions."}
	case "STDOUT_CONFLICT":
		return []string{"Choose either stdout or a file destination, but not both at once."}
	case "INVALID_ENV":
		return []string{"Use --env KEY=VALUE."}
	case "MISSING_CODE":
		return []string{"Provide code with -c/--code, -f/--file, or stdin."}
	case "UNSUPPORTED_LANGUAGE":
		return []string{"Use one of: python, javascript, typescript, r, java, bash."}
	case "MISSING_REQUIRED_INPUT":
		return []string{"For agr pre-cache-image-task get, provide a non-empty --pre-cache-image-id alone for image pre-caching, or <image-digest> with --image and --image-registry-type. --pre-cache-type image_volume requires the complete image triple."}
	case "CONFLICTING_INPUTS":
		return []string{
			"Use only one of the mutually exclusive input forms documented by the command help.",
			"For agr instance code run, use only one of -c/--code, -f/--file, or piped stdin.",
			"For agr pre-cache-image-task get, use --pre-cache-image-id alone for image pre-caching or the complete image triple (<image-digest>, --image, --image-registry-type), not both. --pre-cache-type image_volume requires the triple and cannot use a task ID.",
		}
	case "ADB_NOT_FOUND":
		return []string{"Install Android SDK Platform-Tools or set ADB_PATH to a valid adb binary."}
	case "MISSING_SEPARATOR":
		return []string{"Insert -- before adb arguments, for example: agr instance mobile adb <id> -- devices."}
	case "MISSING_COMMAND_SEPARATOR":
		return []string{"Insert -- before the remote command, for example: agr instance exec <id> -- ls -la."}
	case "MISSING_ACTION":
		return []string{"Run: agr api call <Action> --request '{\"...\":\"...\"}'."}
	case "CONFLICTING_FLAGS":
		return []string{"Review the command help and provide only one option from each mutually exclusive flag set."}
	case "INVALID_CLEANUP":
		return []string{"Use one of: always, success, never."}
	case "UNIMPLEMENTED_COMMAND":
		return []string{"Update the CLI implementation so the generated command has a runtime hook."}
	case "PARTIAL_DELETE_FAILED":
		return []string{"Inspect the warnings and retry the failed resource deletions individually."}
	case "TOOL_NOT_FOUND":
		return []string{"agr tool list", "Verify the tool ID is correct and the tool has not been deleted."}
	case "INVALID_REQUEST_INPUT":
		return []string{"Review the command schema for valid flag values or the expected JSON shape.", "agr schema -o json"}
	case "INVALID_IDLE_TTL":
		return []string{"Use a whole number with one unit, for example --idle-ttl 30m, --idle-ttl 12h, or --idle-ttl 3d.", "agr schema pre-cache-image-cleanup-policy.create -o json"}
	default:
		return []string{"agr schema -o json", "Review the command help and retry with valid flags or arguments."}
	}
}

// meaningForLocalFailure describes a failure code emitted by one command or a
// shared helper, where the kind alone does not identify the condition.
func meaningForLocalFailure(code string) string {
	switch code {
	case "WAIT_TIMEOUT":
		return "Polling a resource did not reach the awaited state before the wait budget expired. Failure.Details carries ResourceType, ResourceId, Operation, LastStatus, Attempts and Elapsed."
	case "PROMPT_TIMEOUT":
		return "No ACP reply arrived within --timeout; the turn outcome is unknown and was not resent."
	case "WEB_READY_TIMEOUT":
		return "The native Web console did not become ready within --timeout."
	case "UPDATE_CHECK_FAILED":
		return "The CLI could not fetch the latest release version."
	case "WAIT_FAILED":
		return "The awaited resource finished in a failed state. Failure.Details carries LastStatus and, when available, StatusReason."
	case "WAIT_PREEMPTED":
		return "Another operation superseded the awaited one, so it will not complete as requested."
	case "EMPTY_DEPLOYMENT_TOKEN":
		return "The control plane returned an empty Deployment access token."
	case "BROWSER_OPEN_FAILED":
		return "The browser launcher could not be started."
	case "PROMPT_FAILED":
		return "The ACP session reported a failed prompt turn. The outcome is unknown and was not resent."
	case "SESSION_CREATE_FAILED":
		return "The ACP session could not be created on the harness."
	case "SESSION_RESTORE_FAILED":
		return "The requested ACP session could not be restored."
	case "DATA_PLANE_SESSION_ERROR":
		return "The instance login data-plane PTY session failed. When an uppercase Connect code is available, stderr prints it on a ConnectCode: line."
	case "DEPLOYMENT_NOT_ACTIVE":
		return "The Deployment is not ACTIVE, so the harness cannot serve traffic yet."
	case "HARNESS_NOT_DEPLOYED":
		return "The harness has no Deployment, so there is no data-plane endpoint to reach."
	case "HARNESS_NOT_PUBLISHED":
		return "The harness has no PUBLISHED revision."
	case "HARNESS_WEB_UNSUPPORTED_ENGINE":
		return "The published revision uses an engine that has no native Web console."
	case "PROVIDER_NOT_FOUND":
		return "The requested credential provider does not exist."
	case "IDENTITY_NOT_FOUND":
		return "The requested workload identity does not exist."
	case "REVISION_NOT_FOUND":
		return "The harness has no revision matching the requested reference."
	case "INVALID_POSITIONAL_ARG":
		return "A positional argument that must be an integer was not a valid integer."
	case "INVALID_FILE_INPUT":
		return "A JSON or file input could not be read from the referenced file or stdin."
	case "INVALID_FILTER":
		return "A filter flag was empty or malformed."
	case "DUPLICATE_FILTER":
		return "The same filter was set more than once."
	case "INVALID_TAG":
		return "A tag was not in key=value form."
	case "DUPLICATE_TAG":
		return "The same tag key was provided more than once."
	case "FLAG_CONFLICT":
		return "Mutually exclusive flags were combined."
	case "STDIN_CONFLICT":
		return "More than one input tried to read the same stdin stream."
	case "PROXY_BIND_FAILED":
		return "The local proxy could not bind the requested address and port."
	case "CONFIRMATION_REQUIRED":
		return "A destructive command needs --yes when stdin is not an interactive terminal."
	case "NO_UPDATE_FIELDS", "NOTHING_TO_UPDATE":
		return "The update command was called without any field to change."
	case "INVALID_SECRET":
		return "The managed secret value is empty or exceeds the supported size."
	case "MISSING_SECRET":
		return "Neither --secret nor --from-stdin provided a secret value."
	case "AFFINITY_DISABLED":
		return "An affinity id was provided for a Deployment that does not enable affinity."
	case "DEBUG_MOUNT_CONFLICT":
		return "Debug mount options conflict with the source tool or with each other."
	case "DEBUG_ROLE_ARN_REQUIRED":
		return "The selected source tool has no RoleArn, which image storage mounts require."
	case "WAIT_REQUIRES_PUBLISH":
		return "--wait was used on a revision create command without --publish."
	case "INVALID_REVISION":
		return "A revision number is not a positive integer."
	case "INVALID_REVISION_REF":
		return "A revision reference is not a revision number, live, latest or draft."
	case "INVALID_TOOL_REFERENCE":
		return "A tool reference is not <record-id> or <record-id>/<version-id>."
	case "INVALID_TOOL_TYPE":
		return "The requested market tool type is not mcp, skill or plugin."
	case "INVALID_PROMPT_INPUT":
		return "The prompt text from an argument or stdin is missing, empty or too large."
	case "INVALID_TIMEOUT":
		return "The timeout value is not a positive Go duration such as 30s or 5m."
	case "DEFAULT_MODEL_NOT_SELECTED":
		return "The supplied --default-model names a model outside the selection made with --model."
	case "DUPLICATE_MODEL":
		return "The same model id was registered twice."
	case "DUPLICATE_MODEL_REFERENCE":
		return "The same model reference was provided twice."
	case "INVALID_MODEL":
		return "A model registration has an empty or invalid model id."
	case "INVALID_MODEL_REFERENCE":
		return "A model reference is not <provider-id>:<model-id>."
	case "INVALID_REGISTRY_REFERENCE":
		return "A registry reference is not <registry-id>/<record-id>/<version-id>."
	case "MISSING_MODEL":
		return "The Harness needs at least one model reference."
	case "INVALID_NETWORK_MODE":
		return "The requested network mode is not supported for a managed harness."
	case "NETWORK_CONFLICT":
		return "A VPC shortcut flag disagrees with the matching VpcConfig field inside --initialize-configuration."
	case "ROLE_ARN_CONFLICT":
		return "Two different role ARNs were provided for the same harness."
	case "INVALID_SESSION_SPACE":
		return "The session space id is empty or malformed."
	case "DUPLICATE_MCP_NAME":
		return "Two MCP servers resolve to the same name."
	case "INVALID_MCP":
		return "An MCP server definition is invalid."
	case "INVALID_MCP_CREDENTIAL":
		return "An MCP credential is not <name>=<provider-id>/<user-id>/<scope> or was set twice."
	case "INVALID_MCP_HEADER":
		return "An MCP header is not <name>:<Header>=<value> or contains invalid characters."
	case "INVALID_MCP_NAME":
		return "An MCP server name is invalid."
	case "UNKNOWN_MCP_NAME":
		return "A header or credential names an MCP server that no --mcp declares."
	case "UNUSED_MCP_CREDENTIAL":
		return "An MCP credential was provided but no header uses ${credential}."
	default:
		return "The command line arguments are invalid for the requested command."
	}
}

func fixForLocalFailure(code string) []string {
	switch code {
	case "WAIT_TIMEOUT":
		return []string{
			"Check the resource with its get or list command, for example agr instance get <instance-id> or agr instance list. Add --wait where the status command supports it.",
			"Confirm that the original request created no resource before re-submitting it.",
		}
	case "PROMPT_TIMEOUT":
		return []string{"Raise --timeout, or continue with --session-id and --affinity-id."}
	case "WEB_READY_TIMEOUT":
		return []string{"Raise --timeout, or check Deployment and instance health before retrying.", "Use --no-open to skip the readiness wait."}
	case "UPDATE_CHECK_FAILED":
		return []string{"Check network connectivity and retry.", "Run: agr status"}
	case "WAIT_FAILED":
		return []string{"Read StatusReason with the matching get command, fix the cause, then retry."}
	case "WAIT_PREEMPTED":
		return []string{"Inspect the resource to see which operation took effect, then retry if needed."}
	case "EMPTY_DEPLOYMENT_TOKEN":
		return []string{"Retry the command; if it persists, check Deployment token permissions.", "Run: agr doctor"}
	case "BROWSER_OPEN_FAILED":
		return []string{"Rerun with --no-open --show-token to print the credential-bearing AccessURL, then open it manually."}
	case "DATA_PLANE_SESSION_ERROR":
		return []string{"Run: agr instance get <id>", "Rerun: agr instance login <id> --debug"}
	case "PROMPT_FAILED", "SESSION_CREATE_FAILED", "SESSION_RESTORE_FAILED":
		return []string{"Run: agr harness endpoint <id> --check", "Rerun with --debug to inspect the redacted ACP error chain."}
	case "DEPLOYMENT_NOT_ACTIVE":
		return []string{"Wait for the Deployment to become ACTIVE, then retry.", "Run: agr harness status <id>"}
	case "HARNESS_NOT_DEPLOYED", "HARNESS_NOT_PUBLISHED":
		return []string{"Publish the harness revision first: agr harness revision publish <id> <revision> --wait", "Run: agr harness status <id>"}
	case "HARNESS_WEB_UNSUPPORTED_ENGINE":
		return []string{"Publish a revision that uses the dsh engine to use the Web console."}
	case "PROVIDER_NOT_FOUND":
		return []string{"Run: agr credential provider list", "Verify the provider id and that it has not been deleted."}
	case "IDENTITY_NOT_FOUND":
		return []string{"Run: agr identity list", "Verify the workload identity id and that it has not been deleted."}
	case "REVISION_NOT_FOUND":
		return []string{"Run: agr harness revision list <id>", "Use a revision number, live, latest or draft."}
	case "INVALID_POSITIONAL_ARG":
		return []string{"Pass an integer value for the positional argument.", "Run: agr schema <command> -o json"}
	case "INVALID_FILE_INPUT":
		return []string{"Check that the file exists and is readable, or pipe valid JSON on stdin."}
	case "INVALID_FILTER":
		return []string{"Provide a non-empty filter value, or omit the flag."}
	case "DUPLICATE_FILTER":
		return []string{"Set each filter flag once."}
	case "INVALID_TAG":
		return []string{
			"For agr harness create, agr harness update, agr model-provider create, or agr model-provider update, use --tags key=value, for example --tags env=prod.",
			"On agr harness list or agr model-provider list, use --tag key=value, for example --tag env=prod.",
		}
	case "DUPLICATE_TAG":
		return []string{"Pass each tag key once."}
	case "FLAG_CONFLICT":
		return []string{"Review the command help and provide only one option from each mutually exclusive set."}
	case "STDIN_CONFLICT":
		return []string{"Read stdin from only one flag or argument per invocation."}
	case "PROXY_BIND_FAILED":
		return []string{"Choose another --port, or --port 0 to pick a free port."}
	case "CONFIRMATION_REQUIRED":
		return []string{"Re-run with --yes to confirm.", "Use -o json in automation so the confirmation path is explicit."}
	case "NO_UPDATE_FIELDS", "NOTHING_TO_UPDATE":
		return []string{"Provide at least one field to update.", "Run: agr schema <command> -o json"}
	case "INVALID_SECRET":
		return []string{"Provide a non-empty secret within the supported size."}
	case "MISSING_SECRET":
		return []string{"Provide --secret <value>, or pipe the value with --from-stdin."}
	case "AFFINITY_DISABLED":
		return []string{"Remove --affinity-id, or enable affinity on the Deployment."}
	case "DEBUG_MOUNT_CONFLICT":
		return []string{"Keep each mount name unique and consistent with the source tool.", "Run: agr instance debug --help"}
	case "DEBUG_ROLE_ARN_REQUIRED":
		return []string{
			"Select a source tool that already has RoleArn configured.",
			"To create a source tool, pass --role-arn <arn> to agr tool create along with the required tool settings.",
		}
	case "WAIT_REQUIRES_PUBLISH":
		return []string{"Add --publish, or drop --wait."}
	case "INVALID_REVISION":
		return []string{"Use a positive integer revision number.", "Run: agr harness revision list <id>"}
	case "INVALID_REVISION_REF":
		return []string{"Use a revision number, live, latest or draft."}
	case "INVALID_TOOL_REFERENCE":
		return []string{"Use <record-id> or <record-id>/<version-id>.", "Run: agr harness tool list -o json"}
	case "INVALID_TOOL_TYPE":
		return []string{"Use one of: mcp, skill, plugin."}
	case "INVALID_PROMPT_INPUT":
		return []string{"Pass the prompt as an argument or with '-', and keep it under 4 MiB."}
	case "INVALID_TIMEOUT":
		return []string{"Use a positive Go duration such as 30s, 5m or 2m."}
	case "DEFAULT_MODEL_NOT_SELECTED":
		return []string{"Add the model with --model, or set --default-model to one of the selected --model values."}
	case "DUPLICATE_MODEL", "DUPLICATE_MODEL_REFERENCE":
		return []string{"Register each model or provider once."}
	case "INVALID_MODEL":
		return []string{"Give each model a non-empty ID on the registration."}
	case "INVALID_MODEL_REFERENCE":
		return []string{"Use <model-provider-id>:<model-id>.", "Run: agr model-provider list -o json"}
	case "INVALID_REGISTRY_REFERENCE":
		return []string{"Use <registry-id>/<record-id>/<version-id>."}
	case "MISSING_MODEL":
		return []string{"Pass at least one --model <provider-id>:<model-id> to agr harness create or agr harness update."}
	case "INVALID_NETWORK_MODE":
		return []string{"Use VPC networking for a managed harness."}
	case "NETWORK_CONFLICT":
		return []string{"Set the subnet and security group in one place. Use --subnet-id and --security-group-id, or set VpcConfig inside --initialize-configuration."}
	case "ROLE_ARN_CONFLICT":
		return []string{"Set the role ARN in exactly one place."}
	case "INVALID_SESSION_SPACE":
		return []string{"Run: agr session space list", "Use a non-empty session space id."}
	case "DUPLICATE_MCP_NAME":
		return []string{"Give every --mcp server a unique name."}
	case "INVALID_MCP":
		return []string{"Check the --mcp source format.", "Run: agr harness create --help"}
	case "INVALID_MCP_CREDENTIAL":
		return []string{"Use --mcp-credential <name>=<provider-id>/<user-id>/<scope>, once per server."}
	case "INVALID_MCP_HEADER":
		return []string{"Use --mcp-header <name>:<Header>=<value> with a valid header name and no control characters."}
	case "INVALID_MCP_NAME":
		return []string{"Use a short MCP name without spaces or reserved characters."}
	case "UNKNOWN_MCP_NAME":
		return []string{"Declare the MCP server with --mcp before referencing it."}
	case "UNUSED_MCP_CREDENTIAL":
		return []string{"Add a header using ${credential} or drop the credential."}
	default:
		return []string{"agr schema -o json", "Review the command help and retry with valid flags or arguments."}
	}
}
