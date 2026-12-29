package cli

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"

type commandScope uint8

const (
	declaredCommands commandScope = iota
	declaredArray                 // COMMAND_FAILED historically renders [] instead of null.
	allCommands
	startupConfigCommands
	authenticatedCommands
	remoteCommands
	tunnelParent
	tunnelCommands
	withoutJSON
)

// The map key is the exact Code. By default the scope is the set of schema
// declarers and Related points to agr doctor.
type errorDefinition struct {
	ExplainOnly    bool // Exit aliases and SDK umbrellas are never emitted.
	Kind           string
	ExitCode       int
	ExitCodeVaries bool
	Retryable      bool
	Meaning        string
	Fix            []string
	Related        []string
	Scope          commandScope
}

var errorDefinitions = map[string]errorDefinition{
	"ACP_AUTH_FAILED": {
		Kind: output.KindAuthOrPermission, ExitCode: output.ExitAuthOrPermission,
		Meaning: "The Deployment token was rejected by the ACP data plane (HTTP 401 or 403).",
		Fix: []string{
			"Check AcquireDeploymentToken permission and the data-plane domain, then retry.",
			"Run: agr doctor",
		},
	},
	"ACP_HTTP_ERROR": {
		Kind: output.KindNetwork, ExitCode: output.ExitNetwork, Retryable: true,
		Meaning: "The ACP data-plane endpoint returned a non-2xx HTTP response, such as HTTP 400, 404, or 500.",
		Fix: []string{
			"Inspect Failure.Details.HTTPStatus and, when present, Failure.Details.PlatformCode to identify the cause before retrying.",
			"Check the endpoint with agr harness endpoint <id> --check.",
		},
	},
	"ACP_UNAVAILABLE": {
		Kind: output.KindNetwork, ExitCode: output.ExitNetwork, Retryable: true,
		Meaning: "The ACP data-plane endpoint did not answer, returned a retryable gateway status, or the connection was interrupted. Gateway responses include HTTPStatus and Operation in Failure.Details, plus the platform-returned PlatformCode and PlatformRequestId when available.",
		Fix: []string{
			"Check that the Deployment is ACTIVE and the instance is reachable, then retry.",
			"Use --debug for the observed cause; a retry may start another instance.",
		},
	},
	"ACP_UNREACHABLE": {
		Kind: output.KindNetwork, ExitCode: output.ExitNetwork, Retryable: true,
		Meaning: "The ACP data-plane endpoint did not answer, returned a retryable gateway status, or the connection was interrupted. Gateway responses include HTTPStatus and Operation in Failure.Details, plus the platform-returned PlatformCode and PlatformRequestId when available.",
		Fix: []string{
			"Check that the Deployment is ACTIVE and the instance is reachable, then retry.",
			"Use --debug for the observed cause; a retry may start another instance.",
		},
	},
	"ADB_NOT_FOUND": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The adb binary was not found on the local machine.",
		Fix:     []string{"Install Android SDK Platform-Tools or set ADB_PATH to a valid adb binary."},
	},
	"AFFINITY_DISABLED": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "An affinity id was provided for a Deployment that does not enable affinity.",
		Fix:     []string{"Remove --affinity-id, or enable affinity on the Deployment."},
	},
	"AUTH": {
		ExplainOnly: true,
		Kind:        output.KindAuthOrPermission, ExitCode: output.ExitAuthOrPermission, Scope: authenticatedCommands,
		Meaning: "Tencent Cloud credentials are missing, invalid, or unauthorized.",
		Fix: []string{
			"agr init --secret-id <id> --secret-key <key>",
			"agr doctor",
		},
	},
	"AUTH_FAILED": {
		ExplainOnly: true,
		Kind:        output.KindAuthOrPermission, ExitCode: output.ExitAuthOrPermission,
		Meaning: "Umbrella explanation for Tencent Cloud authentication and authorization failures (AuthFailure.* and UnauthorizedOperation.*). The CLI reports the original SDK code and never emits AUTH_FAILED.",
		Fix: []string{
			"agr init --secret-id <id> --secret-key <key>",
			"agr doctor",
		},
	},
	"BROWSER_OPEN_FAILED": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError,
		Meaning: "The browser launcher could not be started.",
		Fix:     []string{"Rerun with --no-open --show-token to print the credential-bearing AccessURL, then open it manually."},
	},
	"CANCELED": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError, Scope: allCommands,
		Meaning: "The command was canceled, for example by Ctrl+C or a canceled context. Any remote operation that had started may still finish.",
		Fix: []string{
			"Run the command again if the cancellation was unexpected.",
			"In JSON output, check Failure.Details for any operation context recorded before cancellation.",
		},
	},
	"CLIENT_TOKEN_CONFLICT": {
		Kind: output.KindConflict, ExitCode: output.ExitGenericError,
		Meaning: "The client token has already been used to create a resource.",
		Fix:     []string{"Use a new --client-token for a new resource, or recover the original resource from your local record."},
	},
	"COMMAND_FAILED": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError, ExitCodeVaries: true, Scope: declaredArray,
		Meaning: "The standalone command-tree builder received a nonzero handler exit with no classified failure and preserved the original exit code. ExitCode 1 is the default for kind=error.",
		Fix: []string{
			"Inspect the command's stderr and actual exit status.",
			"Rerun with --debug to inspect the redacted error chain.",
		},
	},
	"CONFIG_EXISTS": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The local AGR config file already exists and init was asked to create it again.",
		Fix: []string{
			"Rerun with --overwrite if replacing the local config is intended.",
			"agr config path",
		},
	},
	"CONFIG_INIT_FAILED": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The CLI could not determine, create, read, or write the local configuration file.",
		Fix: []string{
			"Check the config file path, HOME, and local file permissions.",
			"agr config path",
		},
	},
	"CONFIG_WRITE_FAILED": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The local CLI configuration is invalid or could not be updated.",
		Fix: []string{
			"agr config show -o json",
			"Review the config key, value, and local file permissions before retrying.",
		},
	},
	"CONFIRMATION_REQUIRED": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A destructive CLI command or MCP tool call requires explicit confirmation.",
		Fix: []string{
			"For a CLI command, re-run with --yes to confirm.",
			"For an MCP tool call, pass confirm: true in the tool arguments.",
			"To preview a deletion, pass dry_run: true if the MCP tool supports it.",
		},
	},
	"CONFLICTING_FLAGS": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The provided combination of flags is mutually incompatible.",
		Fix:     []string{"Review the command help and provide only one option from each mutually exclusive flag set."},
	},
	"CONFLICTING_INPUTS": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "Mutually exclusive inputs or input combinations were provided together.",
		Fix: []string{
			"Use only one of the mutually exclusive input forms documented by the command help.",
			"For agr instance code run, use only one of -c/--code, -f/--file, or piped stdin.",
			"For agr pre-cache-image-task get, choose either --pre-cache-image-id or the complete image triple (<image-digest>, --image, --image-registry-type). Use --pre-cache-type image_volume for a pcvol- ID.",
		},
	},
	"DATA_PLANE_SESSION_ERROR": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError,
		Meaning: "The instance login data-plane PTY session failed. When an uppercase Connect code is available, stderr prints it on a ConnectCode: line.",
		Fix: []string{
			"Run: agr instance get <id>",
			"Rerun: agr instance login <id> --debug",
		},
	},
	"DEBUG_MOUNT_CONFLICT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "Debug mount options conflict with the source tool or with each other.",
		Fix: []string{
			"Keep each mount name unique and consistent with the source tool.",
			"Run: agr instance debug --help",
		},
	},
	"DEBUG_ROLE_ARN_REQUIRED": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The selected source tool has no RoleArn, which image storage mounts require.",
		Fix: []string{
			"Select a source tool that already has RoleArn configured.",
			"To create a source tool, pass --role-arn <arn> to agr tool create along with the required tool settings.",
		},
	},
	"DEFAULT_MODEL_NOT_SELECTED": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The supplied --default-model names a model outside the selection made with --model.",
		Fix:     []string{"Add the model with --model, or set --default-model to one of the selected --model values."},
	},
	"DEPLOYMENT_NOT_ACTIVE": {
		Kind: output.KindConflict, ExitCode: output.ExitConflict,
		Meaning: "The Deployment is not ACTIVE, so the harness cannot serve traffic yet.",
		Fix: []string{
			"Wait for the Deployment to become ACTIVE, then retry.",
			"Run: agr harness status <id>",
		},
	},
	"DNS_ERROR": {
		Kind: output.KindNetwork, ExitCode: output.ExitNetwork, Scope: allCommands,
		Meaning: "A network operation failed. Mobile tunnel handshake failures report Failure.Details.Stage=websocket_handshake. When available, details include Endpoint, TimeoutMs (the initial budget), HTTPStatus and a RequestId from an allowlisted response header.",
		Fix: []string{
			"Check the endpoint, network, DNS, and access credentials.",
			"Use --debug for the observed cause. A retry may repeat a business operation; check its outcome first.",
		},
	},
	"DOCTOR_CHECKS_FAILED": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage, ExitCodeVaries: true,
		Meaning: "The default is kind=usage (exit 2) for configuration errors. Doctor reports the first failing check's kind, exit code, and retryability. Missing credentials and rejected authentication or authorization report kind=auth (exit 4). Connectivity transport errors report kind=network (exit 1, retryable). Failure.Details.Check names the check.",
		Fix: []string{
			"Review the failed doctor check details and fix them before retrying.",
			"agr doctor",
		},
	},
	"DUPLICATE_FILTER": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The same filter was set more than once.",
		Fix:     []string{"Set each filter flag once."},
	},
	"DUPLICATE_MCP_NAME": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "Two MCP servers resolve to the same name.",
		Fix:     []string{"Give every --mcp server a unique name."},
	},
	"DUPLICATE_MODEL": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The same model id was registered twice.",
		Fix:     []string{"Register each model or provider once."},
	},
	"DUPLICATE_MODEL_REFERENCE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The same model reference was provided twice.",
		Fix:     []string{"Register each model or provider once."},
	},
	"DUPLICATE_TAG": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The same tag key was provided more than once.",
		Fix:     []string{"Pass each tag key once."},
	},
	"EMPTY_DEPLOYMENT_TOKEN": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError,
		Meaning: "The control plane returned an empty Deployment access token.",
		Fix: []string{
			"Retry the command; if it persists, check Deployment token permissions.",
			"Run: agr doctor",
		},
	},
	"ERROR": {
		ExplainOnly: true,
		Kind:        output.KindGenericError, ExitCode: output.ExitGenericError, Scope: allCommands,
		Meaning: "The command failed for a non-usage, non-auth reason.",
		Fix: []string{
			"Inspect Failure.Code, Failure.Kind, and Failure.Hint in -o json output.",
			"Run: agr doctor",
		},
	},
	"FILE_AUTH_FAILED": {
		Kind: output.KindAuthOrPermission, ExitCode: output.ExitAuthOrPermission,
		Meaning: "The sandbox file endpoint rejected the access token or sandbox user (HTTP 401).",
		Fix: []string{
			"Check the sandbox access token and the data-plane domain.",
			"Use --user to select an account that exists in the sandbox image.",
		},
	},
	"FLAG_CONFLICT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "Mutually exclusive flags were combined.",
		Fix:     []string{"Review the command help and provide only one option from each mutually exclusive set."},
	},
	"HARNESS_NOT_DEPLOYED": {
		Kind: output.KindConflict, ExitCode: output.ExitConflict,
		Meaning: "The harness has no Deployment, so there is no data-plane endpoint to reach.",
		Fix: []string{
			"Publish the harness revision first: agr harness revision publish <id> <revision> --wait",
			"Run: agr harness status <id>",
		},
	},
	"HARNESS_NOT_PUBLISHED": {
		Kind: output.KindConflict, ExitCode: output.ExitConflict,
		Meaning: "The harness has no PUBLISHED revision.",
		Fix: []string{
			"Publish the harness revision first: agr harness revision publish <id> <revision> --wait",
			"Run: agr harness status <id>",
		},
	},
	"HARNESS_WEB_UNSUPPORTED_ENGINE": {
		Kind: output.KindConflict, ExitCode: output.ExitConflict,
		Meaning: "The published revision uses an engine that has no native Web console.",
		Fix:     []string{"Publish a revision that uses the dsh engine to use the Web console."},
	},
	"IDENTITY_NOT_FOUND": {
		Kind: output.KindNotFound, ExitCode: output.ExitNotFound,
		Meaning: "The requested workload identity does not exist.",
		Fix: []string{
			"Run: agr identity list",
			"Verify the workload identity id and that it has not been deleted.",
		},
	},
	"INSTANCE_NOT_FOUND": {
		Kind: output.KindNotFound, ExitCode: output.ExitGenericError,
		Meaning: "The requested sandbox instance or local tunnel record does not exist.",
		Fix: []string{
			"agr instance list",
			"Use an active InstanceId, or recreate/connect the resource.",
		},
	},
	"INTERNAL_ERROR": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError, Scope: allCommands,
		Meaning: "The CLI could not classify the error. Optional Stage, Operation, Program, Path, Field or Endpoint details identify the observed boundary. The original cause is available in --debug stderr diagnostics; config parse errors retain safe locations instead of quoting unloaded credentials.",
		Fix: []string{
			"agr doctor",
			"Rerun with --debug to inspect the redacted error chain on stderr.",
		},
	},
	"INVALID_ADDRESS": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The requested local bind address is invalid.",
		Fix:     []string{"Use localhost, 127.0.0.1, ::1, or another valid IP address."},
	},
	"INVALID_CLEANUP": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The cleanup policy for a temporary instance is invalid.",
		Fix:     []string{"Use one of: always, success, never."},
	},
	"INVALID_CONFIG": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage, Scope: startupConfigCommands,
		Meaning: "A local CLI configuration value or startup environment variable (such as AGR_UNSTABLE_PREVIEW) is invalid, or the local configuration could not be updated. When AGR_UNSTABLE_PREVIEW is invalid, explain runs against the stable command tree.",
		Fix: []string{
			"Check Failure.Hint and fix or unset any invalid startup environment variable (for example, unset AGR_UNSTABLE_PREVIEW or set AGR_UNSTABLE_PREVIEW=0 or AGR_UNSTABLE_PREVIEW=1).",
			"Run: agr config show -o json",
			"Review the config key, value, and local file permissions before retrying.",
		},
	},
	"INVALID_CONFIG_KEY": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The local CLI configuration is invalid or could not be updated.",
		Fix: []string{
			"agr config show -o json",
			"Review the config key, value, and local file permissions before retrying.",
		},
	},
	"INVALID_ENV": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "One or more environment variables are not in KEY=VALUE format.",
		Fix:     []string{"Use --env KEY=VALUE."},
	},
	"INVALID_FILE_INPUT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A JSON or file input could not be read from the referenced file or stdin.",
		Fix:     []string{"Check that the file exists and is readable, or pipe valid JSON on stdin."},
	},
	"INVALID_FILTER": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A filter flag was empty or malformed.",
		Fix:     []string{"Use --filter name=value with a non-empty name. For a dedicated filter flag, provide a non-empty value or omit the flag."},
	},
	"INVALID_IDLE_TTL": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The idle TTL is not a positive integer followed by a single unit: m, h, or d.",
		Fix: []string{
			"Use a whole number with one unit, for example --idle-ttl 30m, --idle-ttl 12h, or --idle-ttl 3d.",
			"agr schema pre-cache-image-cleanup-policy.create -o json",
		},
	},
	"INVALID_JQ_EXPRESSION": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The --jq filter failed to parse or compile before command execution, or failed while evaluating or encoding the JSON envelope after execution.",
		Fix: []string{
			"For syntax or compile errors, fix the --jq expression and retry.",
			"For evaluation or encoding errors, the command may already have completed; verify its effects before retrying, and check your --jq expression against the JSON envelope structure.",
		},
	},
	"INVALID_JSON_FLAG": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	"INVALID_LOCAL_PATH": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The referenced local file path is missing, unreadable, or not writable.",
		Fix: []string{
			"Verify the local file path exists and has the required read/write permissions.",
			"For MCP, use an absolute local_path under a directory authorized with --allow-dir.",
			"MCP downloads refuse to replace existing files by default. Choose a new path or set overwrite: true to replace the file.",
		},
	},
	"INVALID_MCP": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "An MCP server definition is invalid.",
		Fix: []string{
			"Check the --mcp source format.",
			"Run: agr harness create --help",
		},
	},
	"INVALID_MCP_CREDENTIAL": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "An MCP credential is not <name>=<provider-id>/<user-id>/<scope> or was set twice.",
		Fix:     []string{"Use --mcp-credential <name>=<provider-id>/<user-id>/<scope>, once per server."},
	},
	"INVALID_MCP_HEADER": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "An MCP header is not <name>:<Header>=<value> or contains invalid characters.",
		Fix:     []string{"Use --mcp-header <name>:<Header>=<value> with a valid header name and no control characters."},
	},
	"INVALID_MCP_NAME": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "An MCP server name is invalid.",
		Fix:     []string{"Use a short MCP name without spaces or reserved characters."},
	},
	"INVALID_MODEL": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A model registration has an empty or invalid model id.",
		Fix:     []string{"Give each model a non-empty ID on the registration."},
	},
	"INVALID_MODEL_REFERENCE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A model reference is not <provider-id>:<model-id>.",
		Fix: []string{
			"Use <model-provider-id>:<model-id>.",
			"Run: agr model-provider list -o json",
		},
	},
	"INVALID_NETWORK_MODE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The requested network mode is not supported for a managed harness.",
		Fix:     []string{"Use VPC networking for a managed harness."},
	},
	"INVALID_PAGINATION": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "One or more pagination flags are invalid, or --all needs more pages than allowed by Failure.Details.MaxPages.",
		Fix: []string{
			"Use non-negative values for --offset and --limit.",
			"For agr pre-cache-image-task list, use --offset and --limit (1 to 100) separately from --max-results and --next-token. Even --offset 0 selects standard pagination.",
			"If --all exceeds Failure.Details.MaxPages, narrow the query with filters or paginate manually with --offset and --limit.",
		},
	},
	"INVALID_PORT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The requested port or port specification is invalid.",
		Fix:     []string{"Provide ports in the range 1-65535."},
	},
	"INVALID_POSITIONAL_ARG": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A positional argument that must be an integer was not a valid integer.",
		Fix: []string{
			"Pass an integer value for the positional argument.",
			"Run: agr schema <command> -o json",
		},
	},
	"INVALID_PROMPT_INPUT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The prompt text from an argument or stdin is missing, empty or too large.",
		Fix:     []string{"Pass the prompt as an argument or with '-', and keep it under 4 MiB."},
	},
	"INVALID_REGISTRY_REFERENCE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A registry reference is not <registry-id>/<record-id>/<version-id>.",
		Fix:     []string{"Use <registry-id>/<record-id>/<version-id>."},
	},
	"INVALID_REQUEST_INPUT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A request flag value is invalid, the request input could not be read, or the input has an unexpected shape.",
		Fix: []string{
			"Review the command schema for valid flag values or the expected JSON shape.",
			"agr schema -o json",
		},
	},
	"INVALID_REQUEST_JSON": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	"INVALID_REVISION": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A revision number is not a positive integer.",
		Fix: []string{
			"Use a positive integer revision number.",
			"Run: agr harness revision list <id>",
		},
	},
	"INVALID_REVISION_REF": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A revision reference is not a revision number, live, latest or draft.",
		Fix:     []string{"Use a revision number, live, latest or draft."},
	},
	"INVALID_SECRET": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The managed secret value is empty or exceeds the supported size.",
		Fix:     []string{"Provide a non-empty secret within the supported size."},
	},
	"INVALID_SESSION_SPACE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The session space id is empty or malformed.",
		Fix: []string{
			"Run: agr session space list",
			"Use a non-empty session space id.",
		},
	},
	"INVALID_SHELL": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The requested shell is not supported for completion generation.",
		Fix:     []string{"Use one of: bash, zsh, fish, powershell."},
	},
	"INVALID_TAG": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A tag was not in key=value form.",
		Fix: []string{
			"Use --tags key=value for each tag, for example --tags env=prod.",
			"For commands with a --tag filter, use --tag key=value, for example --tag env=prod.",
		},
	},
	"INVALID_TIMEOUT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The timeout value is not a positive Go duration such as 30s or 5m.",
		Fix:     []string{"Use a positive Go duration such as 30s, 5m or 2m."},
	},
	"INVALID_TOOL": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The referenced tool selection is invalid or incomplete.",
		Fix: []string{
			"Provide a valid --tool-name or --tool-id.",
			"agr tool list -o json",
		},
	},
	"INVALID_TOOL_REFERENCE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A tool reference is not <record-id> or <record-id>/<version-id>.",
		Fix: []string{
			"Use <record-id> or <record-id>/<version-id>.",
			"Run: agr harness tool list -o json",
		},
	},
	"INVALID_TOOL_TYPE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The requested market tool type is not mcp, skill or plugin.",
		Fix:     []string{"Use one of: mcp, skill, plugin."},
	},
	"INVALID_USAGE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The command line arguments are invalid for the requested command.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or arguments.",
		},
	},
	"JQ_REQUIRES_JSON": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "--jq was used without an explicit -o json output mode.",
		Fix:     []string{"Add -o json, for example: agr status -o json --jq '.Data'."},
	},
	"LOCAL_FILE_ACCESS_DISABLED": {Kind: output.KindUsage, ExitCode: output.ExitUsage, Meaning: "The MCP server was started without a local file directory.", Fix: []string{"Use inline transfer or authorize a trusted directory with agr mcp serve --allow-dir."}},
	"MISSING_ACTION": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "agr api call was invoked without the required API action name.",
		Fix:     []string{"Run: agr api call <Action> --request '{\"...\":\"...\"}'."},
	},
	"MISSING_CLOUD_CREDENTIALS": {
		Kind: output.KindAuthOrPermission, ExitCode: output.ExitAuthOrPermission, ExitCodeVaries: true,
		Meaning: "Tencent Cloud credentials are missing. The default is kind=auth (exit 4). 'agr init' reports missing credential inputs as kind=usage (exit 2).",
		Fix: []string{
			"agr init --secret-id <id> --secret-key <key>",
			"agr doctor",
		},
	},
	"MISSING_CODE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "No code input was provided to a code execution command.",
		Fix:     []string{"Provide code with -c/--code, -f/--file, or stdin."},
	},
	"MISSING_COMMAND_SEPARATOR": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The instance exec command is missing the remote command after the required -- separator.",
		Fix:     []string{"Insert -- before the remote command, for example: agr instance exec <id> -- ls -la."},
	},
	"MISSING_INSTANCE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A required sandbox instance id was not provided.",
		Fix: []string{
			"Provide an instance id, or add --create-temp-instance where supported.",
			"agr schema instance.code.run -o json",
		},
	},
	"MISSING_MODEL": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The Harness needs at least one model reference.",
		Fix:     []string{"Pass at least one --model <provider-id>:<model-id> to agr harness create or agr harness update."},
	},
	"MISSING_REQUIRED_ARG": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	"MISSING_REQUIRED_FLAG": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A required flag or request field was omitted, or the command rejected an empty value.",
		Fix: []string{
			"Check agr schema <command> or the command's --help for required flags.",
			"Provide a non-empty value for the required flag or, when using --request, set the corresponding field in the JSON body.",
		},
	},
	"MISSING_REQUIRED_INPUT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A required input or complete input combination is missing or empty.",
		Fix:     []string{"For agr pre-cache-image-task get, provide --pre-cache-image-id pcimg-example or --pre-cache-type image_volume --pre-cache-image-id pcvol-example. Alternatively, provide <image-digest> with --image and --image-registry-type."},
	},
	"MISSING_SECRET": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "Neither --secret nor --from-stdin provided a secret value.",
		Fix:     []string{"Provide --secret <value>, or pipe the value with --from-stdin."},
	},
	"MISSING_SEPARATOR": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The mobile adb command is missing the required -- separator before adb arguments.",
		Fix:     []string{"Insert -- before adb arguments, for example: agr instance mobile adb <id> -- devices."},
	},
	"NDJSON_REQUIRES_STREAM": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "ndjson output was requested without a supported streaming command.",
		Fix:     []string{"Use -o json for a single envelope, or add --stream on a supported streaming command."},
	},
	"NETWORK_CONFLICT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A VPC shortcut flag disagrees with the matching VpcConfig field inside --initialize-configuration.",
		Fix:     []string{"Set the subnet and security group in one place. Use --subnet-id and --security-group-id, or set VpcConfig inside --initialize-configuration."},
	},
	"NETWORK_ERROR": {
		Kind: output.KindNetwork, ExitCode: output.ExitNetwork, Scope: allCommands,
		Meaning: "A network operation failed. Mobile tunnel handshake failures report Failure.Details.Stage=websocket_handshake. When available, details include Endpoint, TimeoutMs (the initial budget), HTTPStatus and a RequestId from an allowlisted response header.",
		Fix: []string{
			"Check the endpoint, network, DNS, and access credentials.",
			"Use --debug for the observed cause. A retry may repeat a business operation; check its outcome first.",
		},
	},
	"NOTHING_TO_UPDATE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The update command was called without any field to change.",
		Fix: []string{
			"Provide at least one field to update.",
			"Run: agr schema <command> -o json",
		},
	},
	"NO_ACTIVE_TUNNEL": {
		Kind: output.KindNotFound, ExitCode: output.ExitGenericError,
		Meaning: "The requested sandbox instance or local tunnel record does not exist.",
		Fix: []string{
			"agr instance list",
			"Use an active InstanceId, or recreate/connect the resource.",
		},
	},
	"NO_UPDATE_FIELDS": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The update command was called without any field to change.",
		Fix: []string{
			"Provide at least one field to update.",
			"Run: agr schema <command> -o json",
		},
	},
	"OUTPUT_TOO_LARGE": {Kind: output.KindUsage, ExitCode: output.ExitUsage, Meaning: "An MCP execution response or file exceeded its size limit.", Fix: []string{"Reduce execution output or file size. Run agr mcp serve --help for limits."}},
	"PARTIAL_DELETE_FAILED": {
		Kind: output.KindPartialSuccess, ExitCode: output.ExitGenericError,
		Meaning: "A bulk delete completed partially and one or more resources failed to delete.",
		Fix:     []string{"Inspect the warnings and retry the failed resource deletions individually."},
	},
	"PORT_IN_USE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage, Scope: tunnelCommands,
		Meaning: "The requested local tunnel port is already in use.",
		Fix:     []string{"Choose another --port or use --port 0."},
	},
	"PROMPT_FAILED": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError,
		Meaning: "The ACP session reported a failed prompt turn. The outcome is unknown and was not resent.",
		Fix: []string{
			"Run: agr harness endpoint <id> --check",
			"Rerun with --debug to inspect the redacted ACP error chain.",
		},
	},
	"PROMPT_TIMEOUT": {
		Kind: output.KindTimeout, ExitCode: output.ExitTimeout,
		Meaning: "No ACP reply arrived within --timeout; the turn outcome is unknown and was not resent.",
		Fix:     []string{"Raise --timeout, or continue with --session-id and --affinity-id."},
	},
	"PROVIDER_NOT_FOUND": {
		Kind: output.KindNotFound, ExitCode: output.ExitNotFound,
		Meaning: "The requested credential provider does not exist.",
		Fix: []string{
			"Run: agr credential provider list",
			"Verify the provider id and that it has not been deleted.",
		},
	},
	"PROXY_BIND_FAILED": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The local proxy could not bind the requested address and port.",
		Fix:     []string{"Choose another --port, or --port 0 to pick a free port."},
	},
	"REMOTE_CODE_FAILED": {
		Kind: output.KindRemoteExecFailed, ExitCode: output.ExitRemoteExecFailed,
		Meaning: "instance code run exits 255 when the sandbox reports a remote exception. The exception is available in Data.Error in JSON output.",
		Fix:     []string{"Inspect Data.Error in -o json output for the exception and traceback."},
	},
	"REMOTE_COMMAND_FAILED": {
		Kind: output.KindRemoteExecFailed, ExitCode: output.ExitRemoteExecFailed, ExitCodeVaries: true,
		Meaning: "The process exit code depends on the command. instance exec and instance mobile adb preserve the remote or ADB process exit code. ExitCode 255 is the remote_execution_failed fallback when no process exit code is forwarded.",
		Fix:     []string{"Use the actual process exit code from the shell or Data.ExitCode in structured output. Inspect Data.Stdout and Data.Stderr when available."},
	},
	"REMOTE_EXECUTION_FAILED": {
		ExplainOnly: true,
		Kind:        output.KindRemoteExecFailed, ExitCode: output.ExitRemoteExecFailed, Scope: remoteCommands,
		Meaning: "255 is the exit code for a remote exception from instance code run and the fallback for remote_execution_failed when no process exit code is forwarded. instance exec and instance mobile adb preserve the remote or ADB process exit code when available.",
		Fix:     []string{"For instance code run, inspect Data.Error in JSON output. For exec or adb, inspect Data.ExitCode, Data.Stdout and Data.Stderr when available."},
	},
	"REQUEST_ARG_CONFLICT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	"REQUEST_FLAG_CONFLICT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	"REVISION_NOT_FOUND": {
		Kind: output.KindNotFound, ExitCode: output.ExitNotFound,
		Meaning: "The harness has no revision matching the requested reference.",
		Fix: []string{
			"Run: agr harness revision list <id>",
			"Use a revision number, live, latest or draft.",
		},
	},
	"ROLE_ARN_CONFLICT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "Two different role ARNs were provided for the same harness.",
		Fix:     []string{"Set the role ARN in exactly one place."},
	},
	"SESSION_CREATE_FAILED": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError,
		Meaning: "The ACP session could not be created on the harness.",
		Fix: []string{
			"Run: agr harness endpoint <id> --check",
			"Rerun with --debug to inspect the redacted ACP error chain.",
		},
	},
	"SESSION_RESTORE_FAILED": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError,
		Meaning: "The requested ACP session could not be restored.",
		Fix: []string{
			"Run: agr harness endpoint <id> --check",
			"Rerun with --debug to inspect the redacted ACP error chain.",
		},
	},
	"SKELETON_UNSUPPORTED": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "--generate-skeleton was used on a command that does not accept request bodies.",
		Fix: []string{
			"Use --generate-skeleton only on request-based commands.",
			"agr schema -o json",
		},
	},
	"STDIN_CONFLICT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "More than one input tried to read the same stdin stream.",
		Fix:     []string{"Read stdin from only one flag or argument per invocation."},
	},
	"STDOUT_CONFLICT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The chosen file download destination conflicts with stdout streaming.",
		Fix:     []string{"Choose either stdout or a file destination, but not both at once."},
	},
	"STREAM_JSON_CONFLICT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "--stream was used together with -o json, which is not supported.",
		Fix:     []string{"Use -o ndjson for machine-readable stream events, or remove --stream to get a JSON envelope."},
	},
	"SUCCESS": {
		ExplainOnly: true,
		Kind:        output.KindSuccess, ExitCode: output.ExitSuccess, Scope: allCommands,
		Meaning: "The command completed successfully.",
		Fix:     []string{"No action needed."},
	},
	"TIMEOUT": {
		Kind: output.KindTimeout, ExitCode: output.ExitTimeout, Retryable: true, Scope: allCommands,
		Meaning: "The command deadline expired before the operation finished. Classified from context.DeadlineExceeded, so the outcome of an interrupted business operation may be unknown.",
		Fix: []string{
			"Check the operation outcome first: list or get the target resource, because a retry may repeat a mutation that already applied.",
			"If the operation did not finish, rerun the same command after a brief wait.",
			"Raise the documented timeout flags if the operation legitimately needs longer.",
		},
	},
	"TOOL_NOT_FOUND": {
		Kind: output.KindNotFound, ExitCode: output.ExitGenericError,
		Meaning: "The requested sandbox tool was not found.",
		Fix: []string{
			"agr tool list",
			"Verify the tool ID or name is correct and has not been deleted.",
		},
	},
	"TTY_REQUIRED": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The command requires an interactive TTY terminal.",
		Fix:     []string{"Run the command from an interactive terminal."},
	},
	"TUNNEL_AUTH_FAILED": {
		Kind: output.KindAuthOrPermission, ExitCode: output.ExitAuthOrPermission, Scope: tunnelCommands,
		Meaning: "The tunnel WebSocket handshake received HTTP 401 or 403. Failure.Details includes Endpoint and TimeoutMs when available. RequestId is included when a valid allowlisted response header is available.",
		Fix:     []string{"Check the tunnel access token and permissions, then reconnect."},
	},
	"TUNNEL_ERROR": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError, Scope: tunnelCommands,
		Meaning: "A local tunnel operation failed; the message retains the observed operation and reason.",
		Fix:     []string{"Inspect the reported operation and use --debug for its underlying cause."},
	},
	"TUNNEL_EXITED": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError, Scope: tunnelParent,
		Meaning: "The background tunnel could not report readiness. Failure.Details.Stage identifies the observed start, exit, protocol, or wait boundary.",
		Fix: []string{
			"Inspect Failure.Details.LogPath when present; --debug includes a redacted tunnel log tail.",
			"Check the executable, local environment, and tunnel endpoint for the reported stage.",
		},
	},
	"TUNNEL_PROTOCOL_ERROR": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError, Scope: tunnelParent,
		Meaning: "The background tunnel could not report readiness. Failure.Details.Stage identifies the observed start, exit, protocol, or wait boundary.",
		Fix: []string{
			"Inspect Failure.Details.LogPath when present; --debug includes a redacted tunnel log tail.",
			"Check the executable, local environment, and tunnel endpoint for the reported stage.",
		},
	},
	"TUNNEL_READY_TIMEOUT": {
		Kind: output.KindTimeout, ExitCode: output.ExitGenericError, Scope: tunnelParent,
		Meaning: "The background tunnel could not report readiness. Failure.Details.Stage identifies the observed start, exit, protocol, or wait boundary.",
		Fix: []string{
			"Inspect Failure.Details.LogPath when present; --debug includes a redacted tunnel log tail.",
			"Check the executable, local environment, and tunnel endpoint for the reported stage.",
		},
	},
	"TUNNEL_START_FAILED": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError, Scope: tunnelParent,
		Meaning: "The background tunnel could not report readiness. Failure.Details.Stage identifies the observed start, exit, protocol, or wait boundary.",
		Fix: []string{
			"Inspect Failure.Details.LogPath when present; --debug includes a redacted tunnel log tail.",
			"Check the executable, local environment, and tunnel endpoint for the reported stage.",
		},
	},
	"UNIMPLEMENTED_COMMAND": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A generated command exists in the command tree but does not have an implementation hook.",
		Fix:     []string{"Update the CLI implementation so the generated command has a runtime hook."},
	},
	"UNKNOWN_MCP_NAME": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "A header or credential names an MCP server that no --mcp declares.",
		Fix:     []string{"Declare the MCP server with --mcp before referencing it."},
	},
	"UNKNOWN_REQUEST_FIELD": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	"UNSUPPORTED_LANGUAGE": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "The selected execution language is not supported.",
		Fix:     []string{"Use one of: python, javascript, typescript, r, java, bash."},
	},
	"UNSUPPORTED_OUTPUT": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage, Scope: withoutJSON,
		Meaning: "The requested output mode is not supported by this command.",
		Fix: []string{
			"Use -o text, or -o ndjson/--stream where the command streams events.",
			"Run: agr schema <command> -o json",
		},
	},
	"UNUSED_MCP_CREDENTIAL": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "An MCP credential was provided but no header uses ${credential}.",
		Fix:     []string{"Add a header using ${credential} or drop the credential."},
	},
	"UPDATE_CHECK_FAILED": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError,
		Meaning: "The CLI could not fetch the latest release version.",
		Fix: []string{
			"Check network connectivity and retry.",
			"Run: agr status",
		},
	},
	"USAGE": {
		ExplainOnly: true,
		Kind:        output.KindUsage, ExitCode: output.ExitUsage, Scope: allCommands,
		Meaning: "The command line arguments, flags, or input are invalid.",
		Fix: []string{
			"Run: agr schema -o json",
			"Review the command help and retry with valid flags or arguments.",
		},
	},
	"WAIT_FAILED": {
		Kind: output.KindGenericError, ExitCode: output.ExitGenericError,
		Meaning: "The awaited resource finished in a failed state. Failure.Details includes LastStatus and, when available, StopReason for instances or StatusReason for tools.",
		Fix:     []string{"Use the matching get command to check the failure reason, fix the cause, then retry."},
	},
	"WAIT_PREEMPTED": {
		Kind: output.KindConflict, ExitCode: output.ExitConflict,
		Meaning: "Another operation superseded the awaited one. Failure.Details includes LastStatus and, when available, StopReason for instances or StatusReason for tools.",
		Fix:     []string{"Inspect the resource to see which operation took effect, then retry if needed."},
	},
	"WAIT_REQUIRES_PUBLISH": {
		Kind: output.KindUsage, ExitCode: output.ExitUsage,
		Meaning: "--wait was used on a revision create command without --publish.",
		Fix:     []string{"Add --publish, or drop --wait."},
	},
	"WAIT_TIMEOUT": {
		Kind: output.KindTimeout, ExitCode: output.ExitTimeout, Retryable: false,
		Meaning: "Polling a resource did not reach the awaited state before the wait budget expired. For mutating commands with --wait, Failure.Retryable is false; when returned, Data and Meta.Effects preserve the confirmed resource, and Failure.Details carries ResourceType, ResourceId, Operation, LastStatus, Attempts and Elapsed (plus command-specific identifiers such as HarnessId when present). For read-only get --wait commands, Failure.Retryable is true.",
		Fix: []string{
			"Check the resource with its get or list command, for example agr instance get <instance-id> --wait or agr instance list, using Data, Meta.Effects, or Failure.Details.ResourceId.",
			"Do not re-submit a create or mutation command until you confirm the remote resource state.",
		},
	},
	"WEB_READY_FAILED": {
		Kind: output.KindNetwork, ExitCode: output.ExitNetwork, ExitCodeVaries: true,
		Meaning: "The native Web console did not answer readiness with HTTP 200, or the readiness request failed. Failure.Details carries the observed HTTPStatus when one was received. HTTP 401 or 403 reports kind=auth (exit 4); every other readiness failure reports kind=network (exit 1).",
		Fix: []string{
			"Check Deployment and instance health, then retry 'agr harness web'.",
			"Use --no-open to print the URL without the readiness wait.",
		},
	},
	"WEB_READY_TIMEOUT": {
		Kind: output.KindTimeout, ExitCode: output.ExitTimeout,
		Meaning: "The native Web console did not become ready within --timeout.",
		Fix: []string{
			"Raise --timeout, or check Deployment and instance health before retrying.",
			"Use --no-open to skip the readiness wait.",
		},
	},
}
