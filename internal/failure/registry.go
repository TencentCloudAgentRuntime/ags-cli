package failure

import "slices"

// Scope selects the commands affected by a code in agr explain.
type Scope uint8

const (
	DeclaredCommands Scope = iota
	DeclaredArray          // COMMAND_FAILED historically renders [] instead of null.
	AllCommands
	StartupConfigCommands
	AuthenticatedCommands
	RemoteCommands
	TunnelParent
	TunnelCommands
	WithoutJSON
)

// Definition describes a code. By default agr explain uses the commands that
// declare the code in their schema and points Related to agr doctor.
type Definition struct {
	ExplainOnly    bool // Exit aliases and SDK umbrellas are never emitted.
	Kind           string
	AlternateKinds []string
	ExitCode       int
	ExitCodeVaries bool
	Retryable      bool
	Meaning        string
	Fix            []string
	ToolHint       string // Tool-safe guidance when the CLI hint refers to flags or commands.
	Related        []string
	Scope          Scope
}

// AllowsKind checks the registered classifications independently of exit overrides.
func (d Definition) AllowsKind(kind string) bool {
	return IsFailureKind(kind) && (kind == d.Kind || slices.Contains(d.AlternateKinds, kind))
}

var registry = map[Code]Definition{
	ACPAuthFailed: {
		Kind: KindAuthOrPermission, ExitCode: ExitAuthOrPermission,
		Meaning: "The Deployment token was rejected by the ACP data plane (HTTP 401 or 403).",
		Fix: []string{
			"Check AcquireDeploymentToken permission and the data-plane domain, then retry.",
			"Run: agr doctor",
		},
	},
	ACPHTTPError: {
		Kind: KindNetwork, ExitCode: ExitNetwork, Retryable: true,
		Meaning: "The ACP data-plane endpoint returned a non-2xx HTTP response, such as HTTP 400, 404, or 500.",
		Fix: []string{
			"Inspect Failure.Details.HTTPStatus and, when present, Failure.Details.PlatformCode to identify the cause before retrying.",
			"Check the endpoint with agr harness endpoint <id> --check.",
		},
	},
	ACPUnavailable: {
		Kind: KindNetwork, ExitCode: ExitNetwork, Retryable: true,
		Meaning: "The ACP data-plane endpoint did not answer, returned a retryable gateway status, or the connection was interrupted. Gateway responses include HTTPStatus and Operation in Failure.Details, plus the platform-returned PlatformCode and PlatformRequestId when available.",
		Fix: []string{
			"Check that the Deployment is ACTIVE and the instance is reachable, then retry.",
			"Use --debug for the observed cause; a retry may start another instance.",
		},
	},
	ACPUnreachable: {
		Kind: KindNetwork, ExitCode: ExitNetwork, Retryable: true,
		Meaning: "The ACP data-plane endpoint did not answer, returned a retryable gateway status, or the connection was interrupted. Gateway responses include HTTPStatus and Operation in Failure.Details, plus the platform-returned PlatformCode and PlatformRequestId when available.",
		Fix: []string{
			"Check that the Deployment is ACTIVE and the instance is reachable, then retry.",
			"Use --debug for the observed cause; a retry may start another instance.",
		},
	},
	ADBNotFound: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The adb binary was not found on the local machine.",
		Fix:     []string{"Install Android SDK Platform-Tools or set ADB_PATH to a valid adb binary."},
	},
	AffinityDisabled: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "An affinity id was provided for a Deployment that does not enable affinity.",
		Fix:     []string{"Remove --affinity-id, or enable affinity on the Deployment."},
	},
	Auth: {
		ExplainOnly: true,
		Kind:        KindAuthOrPermission, ExitCode: ExitAuthOrPermission, Scope: AuthenticatedCommands,
		Meaning: "Tencent Cloud credentials are missing, invalid, or unauthorized.",
		Fix: []string{
			"agr init --secret-id <id> --secret-key <key>",
			"agr doctor",
		},
	},
	AuthFailed: {
		ExplainOnly: true,
		Kind:        KindAuthOrPermission, ExitCode: ExitAuthOrPermission,
		Meaning: "Umbrella explanation for Tencent Cloud authentication and authorization failures (AuthFailure.* and UnauthorizedOperation.*). The CLI reports the original SDK code and never emits AUTH_FAILED.",
		Fix: []string{
			"agr init --secret-id <id> --secret-key <key>",
			"agr doctor",
		},
	},
	BrowserOpenFailed: {
		Kind: KindGenericError, ExitCode: ExitGenericError,
		Meaning: "The browser launcher could not be started.",
		Fix:     []string{"Rerun with --no-open --show-token to print the credential-bearing AccessURL, then open it manually."},
	},
	Canceled: {
		Kind: KindGenericError, ExitCode: ExitGenericError, Scope: AllCommands,
		Meaning: "The command was canceled, for example by Ctrl+C or a canceled context. Any remote operation that had started may still finish.",
		Fix: []string{
			"Run the command again if the cancellation was unexpected.",
			"In JSON output, check Failure.Details for any operation context recorded before cancellation.",
		},
	},
	ClientTokenConflict: {
		ToolHint: "Use a different client_token only for a new operation.",
		Kind:     KindConflict, ExitCode: ExitGenericError,
		Meaning: "The client token has already been used to create a resource.",
		Fix:     []string{"Use a new --client-token for a new resource, or recover the original resource from your local record."},
	},
	CommandFailed: {
		Kind: KindGenericError, ExitCode: ExitGenericError, ExitCodeVaries: true, Scope: DeclaredArray,
		Meaning: "The standalone command-tree builder received a nonzero handler exit with no classified failure and preserved the original exit code. ExitCode 1 is the default for kind=error.",
		Fix: []string{
			"Inspect the command's stderr and actual exit status.",
			"Rerun with --debug to inspect the redacted error chain.",
		},
	},
	ConfigExists: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The local AGR config file already exists and init was asked to create it again.",
		Fix: []string{
			"Rerun with --overwrite if replacing the local config is intended.",
			"agr config path",
		},
	},
	ConfigInitFailed: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The CLI could not determine, create, read, or write the local configuration file.",
		Fix: []string{
			"Check the config file path, HOME, and local file permissions.",
			"agr config path",
		},
	},
	ConfigWriteFailed: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The local CLI configuration is invalid or could not be updated.",
		Fix: []string{
			"agr config show -o json",
			"Review the config key, value, and local file permissions before retrying.",
		},
	},
	ConfirmationRequired: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A destructive CLI command or MCP tool call requires explicit confirmation.",
		Fix: []string{
			"For a CLI command, re-run with --yes to confirm.",
			"For an MCP tool call, pass confirm: true in the tool arguments.",
			"To preview a deletion, pass dry_run: true if the MCP tool supports it.",
		},
	},
	ConflictingFlags: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The provided combination of flags is mutually incompatible.",
		Fix:     []string{"Review the command help and provide only one option from each mutually exclusive flag set."},
	},
	ConflictingInputs: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "Mutually exclusive inputs or input combinations were provided together.",
		Fix: []string{
			"Use only one of the mutually exclusive input forms documented by the command help.",
			"For agr instance code run, use only one of -c/--code, -f/--file, or piped stdin.",
			"For agr pre-cache-image-task get, choose either --pre-cache-image-id or the complete image triple (<image-digest>, --image, --image-registry-type). Use --pre-cache-type image_volume for a pcvol- ID.",
		},
	},
	DataPlaneSessionError: {
		Kind: KindGenericError, ExitCode: ExitGenericError,
		Meaning: "The instance login data-plane PTY session failed. When an uppercase Connect code is available, stderr prints it on a ConnectCode: line.",
		Fix: []string{
			"Run: agr instance get <id>",
			"Rerun: agr instance login <id> --debug",
		},
	},
	DebugMountConflict: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "Debug mount options conflict with the source tool or with each other.",
		Fix: []string{
			"Keep each mount name unique and consistent with the source tool.",
			"Run: agr instance debug --help",
		},
	},
	DebugRoleARNRequired: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The selected source tool has no RoleArn, which image storage mounts require.",
		Fix: []string{
			"Select a source tool that already has RoleArn configured.",
			"To create a source tool, pass --role-arn <arn> to agr tool create along with the required tool settings.",
		},
	},
	DefaultModelNotSelected: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The supplied --default-model names a model outside the selection made with --model.",
		Fix:     []string{"Add the model with --model, or set --default-model to one of the selected --model values."},
	},
	DeploymentNotActive: {
		Kind: KindConflict, ExitCode: ExitConflict,
		Meaning: "The Deployment is not ACTIVE, so the harness cannot serve traffic yet.",
		Fix: []string{
			"Wait for the Deployment to become ACTIVE, then retry.",
			"Run: agr harness status <id>",
		},
	},
	DNSError: {
		Kind: KindNetwork, ExitCode: ExitNetwork, Scope: AllCommands,
		Meaning: "A network operation failed. Mobile tunnel handshake failures report Failure.Details.Stage=websocket_handshake. When available, details include Endpoint, TimeoutMs (the initial budget), HTTPStatus and a RequestId from an allowlisted response header.",
		Fix: []string{
			"Check the endpoint, network, DNS, and access credentials.",
			"Use --debug for the observed cause. A retry may repeat a business operation; check its outcome first.",
		},
	},
	DoctorChecksFailed: {
		Kind: KindUsage, ExitCode: ExitUsage, ExitCodeVaries: true,
		AlternateKinds: []string{KindAuthOrPermission, KindNetwork, KindGenericError, KindNotFound, KindConflict, KindRateLimit, KindTimeout},
		Meaning:        "The default is kind=usage (exit 2) for configuration errors. Doctor reports the first failing check's kind, exit code, and retryability. Missing credentials and rejected authentication or authorization report kind=auth (exit 4). Connectivity transport errors report kind=network (exit 1, retryable). Failure.Details.Check names the check.",
		Fix: []string{
			"Review the failed doctor check details and fix them before retrying.",
			"agr doctor",
		},
	},
	DuplicateFilter: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The same filter was set more than once.",
		Fix:     []string{"Set each filter flag once."},
	},
	DuplicateMCPName: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "Two MCP servers resolve to the same name.",
		Fix:     []string{"Give every --mcp server a unique name."},
	},
	DuplicateModel: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The same model id was registered twice.",
		Fix:     []string{"Register each model or provider once."},
	},
	DuplicateModelReference: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The same model reference was provided twice.",
		Fix:     []string{"Register each model or provider once."},
	},
	DuplicateTag: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The same tag key was provided more than once.",
		Fix:     []string{"Pass each tag key once."},
	},
	EmptyDeploymentToken: {
		Kind: KindGenericError, ExitCode: ExitGenericError,
		Meaning: "The control plane returned an empty Deployment access token.",
		Fix: []string{
			"Retry the command; if it persists, check Deployment token permissions.",
			"Run: agr doctor",
		},
	},
	Error: {
		ExplainOnly: true,
		Kind:        KindGenericError, ExitCode: ExitGenericError, Scope: AllCommands,
		Meaning: "The command failed for a non-usage, non-auth reason.",
		Fix: []string{
			"Inspect Failure.Code, Failure.Kind, and Failure.Hint in -o json output.",
			"Run: agr doctor",
		},
	},
	FileAuthFailed: {
		ToolHint: "Pass an existing sandbox account in the user parameter, or verify the sandbox access token.",
		Kind:     KindAuthOrPermission, ExitCode: ExitAuthOrPermission,
		Meaning: "The sandbox file endpoint rejected the access token or sandbox user (HTTP 401).",
		Fix: []string{
			"Check the sandbox access token and the data-plane domain.",
			"Use --user to select an account that exists in the sandbox image.",
		},
	},
	FlagConflict: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "Mutually exclusive flags were combined.",
		Fix:     []string{"Review the command help and provide only one option from each mutually exclusive set."},
	},
	HarnessNotDeployed: {
		Kind: KindConflict, ExitCode: ExitConflict,
		Meaning: "The harness has no Deployment, so there is no data-plane endpoint to reach.",
		Fix: []string{
			"Publish the harness revision first: agr harness revision publish <id> <revision> --wait",
			"Run: agr harness status <id>",
		},
	},
	HarnessNotPublished: {
		Kind: KindConflict, ExitCode: ExitConflict,
		Meaning: "The harness has no PUBLISHED revision.",
		Fix: []string{
			"Publish the harness revision first: agr harness revision publish <id> <revision> --wait",
			"Run: agr harness status <id>",
		},
	},
	HarnessWebUnsupportedEngine: {
		Kind: KindConflict, ExitCode: ExitConflict,
		Meaning: "The published revision uses an engine that has no native Web console.",
		Fix:     []string{"Publish a revision that uses the dsh engine to use the Web console."},
	},
	IdentityNotFound: {
		Kind: KindNotFound, ExitCode: ExitNotFound,
		Meaning: "The requested workload identity does not exist.",
		Fix: []string{
			"Run: agr identity list",
			"Verify the workload identity id and that it has not been deleted.",
		},
	},
	InstanceNotFound: {
		Kind: KindNotFound, ExitCode: ExitGenericError,
		Meaning: "The requested sandbox instance or local tunnel record does not exist.",
		Fix: []string{
			"agr instance list",
			"Use an active InstanceId, or recreate/connect the resource.",
		},
	},
	InternalError: {
		Kind: KindGenericError, ExitCode: ExitGenericError, Scope: AllCommands,
		Meaning: "The CLI could not classify the error. Optional Stage, Operation, Program, Path, Field or Endpoint details identify the observed boundary. The original cause is available in --debug stderr diagnostics; config parse errors retain safe locations instead of quoting unloaded credentials.",
		Fix: []string{
			"agr doctor",
			"Rerun with --debug to inspect the redacted error chain on stderr.",
		},
	},
	InvalidAddress: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The requested local bind address is invalid.",
		Fix:     []string{"Use localhost, 127.0.0.1, ::1, or another valid IP address."},
	},
	InvalidCleanup: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The cleanup policy for a temporary instance is invalid.",
		Fix:     []string{"Use one of: always, success, never."},
	},
	InvalidConfig: {
		Kind: KindUsage, ExitCode: ExitUsage, Scope: StartupConfigCommands,
		Meaning: "A local CLI configuration value or startup environment variable (such as AGR_UNSTABLE_PREVIEW) is invalid, or the local configuration could not be updated. When AGR_UNSTABLE_PREVIEW is invalid, explain runs against the stable command tree.",
		Fix: []string{
			"Check Failure.Hint and fix or unset any invalid startup environment variable (for example, unset AGR_UNSTABLE_PREVIEW or set AGR_UNSTABLE_PREVIEW=0 or AGR_UNSTABLE_PREVIEW=1).",
			"Run: agr config show -o json",
			"Review the config key, value, and local file permissions before retrying.",
		},
	},
	InvalidConfigKey: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The local CLI configuration is invalid or could not be updated.",
		Fix: []string{
			"agr config show -o json",
			"Review the config key, value, and local file permissions before retrying.",
		},
	},
	InvalidEnv: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "One or more environment variables are not in KEY=VALUE format.",
		Fix:     []string{"Use --env KEY=VALUE."},
	},
	InvalidFileInput: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A JSON or file input could not be read from the referenced file or stdin.",
		Fix:     []string{"Check that the file exists and is readable, or pipe valid JSON on stdin."},
	},
	InvalidFilter: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A filter flag was empty or malformed.",
		Fix:     []string{"Use --filter name=value with a non-empty name. For a dedicated filter flag, provide a non-empty value or omit the flag."},
	},
	InvalidIdleTTL: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The idle TTL is not a positive integer followed by a single unit: m, h, or d.",
		Fix: []string{
			"Use a whole number with one unit, for example --idle-ttl 30m, --idle-ttl 12h, or --idle-ttl 3d.",
			"agr schema pre-cache-image-cleanup-policy.create -o json",
		},
	},
	InvalidJQExpression: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The --jq filter failed to parse or compile before command execution, or failed while evaluating or encoding the JSON envelope after execution.",
		Fix: []string{
			"For syntax or compile errors, fix the --jq expression and retry.",
			"For evaluation or encoding errors, the command may already have completed; verify its effects before retrying, and check your --jq expression against the JSON envelope structure.",
		},
	},
	InvalidJSONFlag: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	InvalidLocalPath: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The referenced local file path is missing, unreadable, or not writable.",
		Fix: []string{
			"Verify the local file path exists and has the required read/write permissions.",
			"For MCP, use an absolute local_path under a directory authorized with --allow-dir.",
			"MCP downloads refuse to replace existing files by default. Choose a new path or set overwrite: true to replace the file.",
		},
	},
	InvalidMCP: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "An MCP server definition is invalid.",
		Fix: []string{
			"Check the --mcp source format.",
			"Run: agr harness create --help",
		},
	},
	InvalidMCPCredential: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "An MCP credential is not <name>=<provider-id>/<user-id>/<scope> or was set twice.",
		Fix:     []string{"Use --mcp-credential <name>=<provider-id>/<user-id>/<scope>, once per server."},
	},
	InvalidMCPHeader: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "An MCP header is not <name>:<Header>=<value> or contains invalid characters.",
		Fix:     []string{"Use --mcp-header <name>:<Header>=<value> with a valid header name and no control characters."},
	},
	InvalidMCPName: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "An MCP server name is invalid.",
		Fix:     []string{"Use a short MCP name without spaces or reserved characters."},
	},
	InvalidModel: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A model registration has an empty or invalid model id.",
		Fix:     []string{"Give each model a non-empty ID on the registration."},
	},
	InvalidModelReference: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A model reference is not <provider-id>:<model-id>.",
		Fix: []string{
			"Use <model-provider-id>:<model-id>.",
			"Run: agr model-provider list -o json",
		},
	},
	InvalidNetworkMode: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The requested network mode is not supported for a managed harness.",
		Fix:     []string{"Use VPC networking for a managed harness."},
	},
	InvalidPagination: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "One or more pagination flags are invalid, or --all needs more pages than allowed by Failure.Details.MaxPages.",
		Fix: []string{
			"Use non-negative values for --offset and --limit.",
			"For agr pre-cache-image-task list, use --offset and --limit (1 to 100) separately from --max-results and --next-token. Even --offset 0 selects standard pagination.",
			"If --all exceeds Failure.Details.MaxPages, narrow the query with filters or paginate manually with --offset and --limit.",
		},
	},
	InvalidPort: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The requested port or port specification is invalid.",
		Fix:     []string{"Provide ports in the range 1-65535."},
	},
	InvalidPositionalArg: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A positional argument that must be an integer was not a valid integer.",
		Fix: []string{
			"Pass an integer value for the positional argument.",
			"Run: agr schema <command> -o json",
		},
	},
	InvalidPromptInput: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The prompt text from an argument or stdin is missing, empty or too large.",
		Fix:     []string{"Pass the prompt as an argument or with '-', and keep it under 4 MiB."},
	},
	InvalidRegistryReference: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A registry reference is not <registry-id>/<record-id>/<version-id>.",
		Fix:     []string{"Use <registry-id>/<record-id>/<version-id>."},
	},
	InvalidRequestInput: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A request flag value is invalid, the request input could not be read, or the input has an unexpected shape.",
		Fix: []string{
			"Review the command schema for valid flag values or the expected JSON shape.",
			"agr schema -o json",
		},
	},
	InvalidRequestJSON: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	InvalidRevision: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A revision number is not a positive integer.",
		Fix: []string{
			"Use a positive integer revision number.",
			"Run: agr harness revision list <id>",
		},
	},
	InvalidRevisionRef: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A revision reference is not a revision number, live, latest or draft.",
		Fix:     []string{"Use a revision number, live, latest or draft."},
	},
	InvalidSecret: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The managed secret value is empty or exceeds the supported size.",
		Fix:     []string{"Provide a non-empty secret within the supported size."},
	},
	InvalidSessionSpace: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The session space id is empty or malformed.",
		Fix: []string{
			"Run: agr session space list",
			"Use a non-empty session space id.",
		},
	},
	InvalidShell: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The requested shell is not supported for completion generation.",
		Fix:     []string{"Use one of: bash, zsh, fish, powershell."},
	},
	InvalidTag: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A tag was not in key=value form.",
		Fix: []string{
			"Use --tags key=value for each tag, for example --tags env=prod.",
			"For commands with a --tag filter, use --tag key=value, for example --tag env=prod.",
		},
	},
	InvalidTimeout: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The timeout value is not a positive Go duration such as 30s or 5m.",
		Fix:     []string{"Use a positive Go duration such as 30s, 5m or 2m."},
	},
	InvalidTool: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The referenced tool selection is invalid or incomplete.",
		Fix: []string{
			"Provide a valid --tool-name or --tool-id.",
			"agr tool list -o json",
		},
	},
	InvalidToolReference: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A tool reference is not <record-id> or <record-id>/<version-id>.",
		Fix: []string{
			"Use <record-id> or <record-id>/<version-id>.",
			"Run: agr harness tool list -o json",
		},
	},
	InvalidToolType: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The requested market tool type is not mcp, skill or plugin.",
		Fix:     []string{"Use one of: mcp, skill, plugin."},
	},
	InvalidUsage: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The command line arguments are invalid for the requested command.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or arguments.",
		},
	},
	JQRequiresJSON: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "--jq was used without an explicit -o json output mode.",
		Fix:     []string{"Add -o json, for example: agr status -o json --jq '.Data'."},
	},
	LocalFileAccessDisabled: {
		ToolHint: "Use inline transfer or ask the server operator to authorize a local directory.",
		Kind:     KindUsage, ExitCode: ExitUsage,
		Meaning: "The MCP server was started without a local file directory.",
		Fix:     []string{"Use inline transfer or authorize a trusted directory with agr mcp serve --allow-dir."},
	},
	MissingAction: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "agr api call was invoked without the required API action name.",
		Fix:     []string{"Run: agr api call <Action> --request '{\"...\":\"...\"}'."},
	},
	MissingCloudCredentials: {
		Kind: KindAuthOrPermission, ExitCode: ExitAuthOrPermission, ExitCodeVaries: true,
		AlternateKinds: []string{KindUsage},
		Meaning:        "Tencent Cloud credentials are missing. The default is kind=auth (exit 4). 'agr init' reports missing credential inputs as kind=usage (exit 2).",
		Fix: []string{
			"agr init --secret-id <id> --secret-key <key>",
			"agr doctor",
		},
	},
	MissingCode: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "No code input was provided to a code execution command.",
		Fix:     []string{"Provide code with -c/--code, -f/--file, or stdin."},
	},
	MissingCommandSeparator: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The instance exec command is missing the remote command after the required -- separator.",
		Fix:     []string{"Insert -- before the remote command, for example: agr instance exec <id> -- ls -la."},
	},
	MissingInstance: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A required sandbox instance id was not provided.",
		Fix: []string{
			"Provide an instance id, or add --create-temp-instance where supported.",
			"agr schema instance.code.run -o json",
		},
	},
	MissingModel: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The Harness needs at least one model reference.",
		Fix:     []string{"Pass at least one --model <provider-id>:<model-id> to agr harness create or agr harness update."},
	},
	MissingRequiredArg: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	MissingRequiredFlag: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A required flag or request field was omitted, or the command rejected an empty value.",
		Fix: []string{
			"Check agr schema <command> or the command's --help for required flags.",
			"Provide a non-empty value for the required flag or, when using --request, set the corresponding field in the JSON body.",
		},
	},
	MissingRequiredInput: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A required input or complete input combination is missing or empty.",
		Fix:     []string{"For agr pre-cache-image-task get, provide --pre-cache-image-id pcimg-example or --pre-cache-type image_volume --pre-cache-image-id pcvol-example. Alternatively, provide <image-digest> with --image and --image-registry-type."},
	},
	MissingSecret: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "Neither --secret nor --from-stdin provided a secret value.",
		Fix:     []string{"Provide --secret <value>, or pipe the value with --from-stdin."},
	},
	MissingSeparator: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The mobile adb command is missing the required -- separator before adb arguments.",
		Fix:     []string{"Insert -- before adb arguments, for example: agr instance mobile adb <id> -- devices."},
	},
	NDJSONRequiresStream: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "ndjson output was requested without a supported streaming command.",
		Fix:     []string{"Use -o json for a single envelope, or add --stream on a supported streaming command."},
	},
	NetworkConflict: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A VPC shortcut flag disagrees with the matching VpcConfig field inside --initialize-configuration.",
		Fix:     []string{"Set the subnet and security group in one place. Use --subnet-id and --security-group-id, or set VpcConfig inside --initialize-configuration."},
	},
	NetworkError: {
		Kind: KindNetwork, ExitCode: ExitNetwork, Scope: AllCommands,
		Meaning: "A network operation failed. Mobile tunnel handshake failures report Failure.Details.Stage=websocket_handshake. When available, details include Endpoint, TimeoutMs (the initial budget), HTTPStatus and a RequestId from an allowlisted response header.",
		Fix: []string{
			"Check the endpoint, network, DNS, and access credentials.",
			"Use --debug for the observed cause. A retry may repeat a business operation; check its outcome first.",
		},
	},
	NothingToUpdate: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The update command was called without any field to change.",
		Fix: []string{
			"Provide at least one field to update.",
			"Run: agr schema <command> -o json",
		},
	},
	NoActiveTunnel: {
		Kind: KindNotFound, ExitCode: ExitGenericError,
		Meaning: "The requested sandbox instance or local tunnel record does not exist.",
		Fix: []string{
			"agr instance list",
			"Use an active InstanceId, or recreate/connect the resource.",
		},
	},
	NoUpdateFields: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The update command was called without any field to change.",
		Fix: []string{
			"Provide at least one field to update.",
			"Run: agr schema <command> -o json",
		},
	},
	OutputTooLarge: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "An MCP execution response or file exceeded its size limit.",
		Fix:     []string{"Reduce execution output or file size. Run agr mcp serve --help for limits."},
	},
	PartialDeleteFailed: {
		ToolHint: "Some deletions may already have been accepted before waiting failed. Inspect Warnings and check remote resource status for Data.FailedIds before retrying.",
		Kind:     KindPartialSuccess, ExitCode: ExitGenericError,
		Meaning: "A bulk delete completed partially and one or more resources failed to delete.",
		Fix:     []string{"Inspect the warnings and retry the failed resource deletions individually."},
	},
	PortInUse: {
		Kind: KindUsage, ExitCode: ExitUsage, Scope: TunnelCommands,
		Meaning: "The requested local tunnel port is already in use.",
		Fix:     []string{"Choose another --port or use --port 0."},
	},
	PromptFailed: {
		Kind: KindGenericError, ExitCode: ExitGenericError,
		Meaning: "The ACP session reported a failed prompt turn. The outcome is unknown and was not resent.",
		Fix: []string{
			"Run: agr harness endpoint <id> --check",
			"Rerun with --debug to inspect the redacted ACP error chain.",
		},
	},
	PromptTimeout: {
		Kind: KindTimeout, ExitCode: ExitTimeout,
		Meaning: "No ACP reply arrived within --timeout; the turn outcome is unknown and was not resent.",
		Fix:     []string{"Raise --timeout, or continue with --session-id and --affinity-id."},
	},
	ProviderNotFound: {
		Kind: KindNotFound, ExitCode: ExitNotFound,
		Meaning: "The requested credential provider does not exist.",
		Fix: []string{
			"Run: agr credential provider list",
			"Verify the provider id and that it has not been deleted.",
		},
	},
	ProxyBindFailed: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The local proxy could not bind the requested address and port.",
		Fix:     []string{"Choose another --port, or --port 0 to pick a free port."},
	},
	RemoteCodeFailed: {
		ToolHint: "Inspect Data.Error in the tool result.",
		Kind:     KindRemoteExecFailed, ExitCode: ExitRemoteExecFailed,
		Meaning: "instance code run exits 255 when the sandbox reports a remote exception. The exception is available in Data.Error in JSON output.",
		Fix:     []string{"Inspect Data.Error in -o json output for the exception and traceback."},
	},
	RemoteCommandFailed: {
		ToolHint: "Inspect Data.ExitCode, Data.Stdout, and Data.Stderr in the tool result.",
		Kind:     KindRemoteExecFailed, ExitCode: ExitRemoteExecFailed, ExitCodeVaries: true,
		Meaning: "The process exit code depends on the command. instance exec and instance mobile adb preserve the remote or ADB process exit code. ExitCode 255 is the remote_execution_failed fallback when no process exit code is forwarded.",
		Fix:     []string{"Use the actual process exit code from the shell or Data.ExitCode in structured output. Inspect Data.Stdout and Data.Stderr when available."},
	},
	RemoteExecutionFailed: {
		ExplainOnly: true,
		Kind:        KindRemoteExecFailed, ExitCode: ExitRemoteExecFailed, Scope: RemoteCommands,
		Meaning: "255 is the exit code for a remote exception from instance code run and the fallback for remote_execution_failed when no process exit code is forwarded. instance exec and instance mobile adb preserve the remote or ADB process exit code when available.",
		Fix:     []string{"For instance code run, inspect Data.Error in JSON output. For exec or adb, inspect Data.ExitCode, Data.Stdout and Data.Stderr when available."},
	},
	RequestArgConflict: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	RequestFlagConflict: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	RevisionNotFound: {
		Kind: KindNotFound, ExitCode: ExitNotFound,
		Meaning: "The harness has no revision matching the requested reference.",
		Fix: []string{
			"Run: agr harness revision list <id>",
			"Use a revision number, live, latest or draft.",
		},
	},
	RoleARNConflict: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "Two different role ARNs were provided for the same harness.",
		Fix:     []string{"Set the role ARN in exactly one place."},
	},
	SessionCreateFailed: {
		Kind: KindGenericError, ExitCode: ExitGenericError,
		Meaning: "The ACP session could not be created on the harness.",
		Fix: []string{
			"Run: agr harness endpoint <id> --check",
			"Rerun with --debug to inspect the redacted ACP error chain.",
		},
	},
	SessionRestoreFailed: {
		Kind: KindGenericError, ExitCode: ExitGenericError,
		Meaning: "The requested ACP session could not be restored.",
		Fix: []string{
			"Run: agr harness endpoint <id> --check",
			"Rerun with --debug to inspect the redacted ACP error chain.",
		},
	},
	SkeletonUnsupported: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "--generate-skeleton was used on a command that does not accept request bodies.",
		Fix: []string{
			"Use --generate-skeleton only on request-based commands.",
			"agr schema -o json",
		},
	},
	StdinConflict: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "More than one input tried to read the same stdin stream.",
		Fix:     []string{"Read stdin from only one flag or argument per invocation."},
	},
	StdoutConflict: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The chosen file download destination conflicts with stdout streaming.",
		Fix:     []string{"Choose either stdout or a file destination, but not both at once."},
	},
	StreamJSONConflict: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "--stream was used together with -o json, which is not supported.",
		Fix:     []string{"Use -o ndjson for machine-readable stream events, or remove --stream to get a JSON envelope."},
	},
	Success: {
		ExplainOnly: true,
		Kind:        KindSuccess, ExitCode: ExitSuccess, Scope: AllCommands,
		Meaning: "The command completed successfully.",
		Fix:     []string{"No action needed."},
	},
	Timeout: {
		Kind: KindTimeout, ExitCode: ExitTimeout, Retryable: true, Scope: AllCommands,
		Meaning: "The command deadline expired before the operation finished. Classified from context.DeadlineExceeded, so the outcome of an interrupted business operation may be unknown.",
		Fix: []string{
			"Check the operation outcome first: list or get the target resource, because a retry may repeat a mutation that already applied.",
			"If the operation did not finish, rerun the same command after a brief wait.",
			"Raise the documented timeout flags if the operation legitimately needs longer.",
		},
	},
	ToolNotFound: {
		Kind: KindNotFound, ExitCode: ExitGenericError,
		Meaning: "The requested sandbox tool was not found.",
		Fix: []string{
			"agr tool list",
			"Verify the tool ID or name is correct and has not been deleted.",
		},
	},
	TTYRequired: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The command requires an interactive TTY terminal.",
		Fix:     []string{"Run the command from an interactive terminal."},
	},
	TunnelAuthFailed: {
		Kind: KindAuthOrPermission, ExitCode: ExitAuthOrPermission, Scope: TunnelCommands,
		Meaning: "The tunnel WebSocket handshake received HTTP 401 or 403. Failure.Details includes Endpoint and TimeoutMs when available. RequestId is included when a valid allowlisted response header is available.",
		Fix:     []string{"Check the tunnel access token and permissions, then reconnect."},
	},
	TunnelError: {
		Kind: KindGenericError, ExitCode: ExitGenericError, Scope: TunnelCommands,
		Meaning: "A local tunnel operation failed; the message retains the observed operation and reason.",
		Fix:     []string{"Inspect the reported operation and use --debug for its underlying cause."},
	},
	TunnelExited: {
		Kind: KindGenericError, ExitCode: ExitGenericError, Scope: TunnelParent,
		Meaning: "The background tunnel could not report readiness. Failure.Details.Stage identifies the observed start, exit, protocol, or wait boundary.",
		Fix: []string{
			"Inspect Failure.Details.LogPath when present; --debug includes a redacted tunnel log tail.",
			"Check the executable, local environment, and tunnel endpoint for the reported stage.",
		},
	},
	TunnelProtocolError: {
		Kind: KindGenericError, ExitCode: ExitGenericError, Scope: TunnelParent,
		Meaning: "The background tunnel could not report readiness. Failure.Details.Stage identifies the observed start, exit, protocol, or wait boundary.",
		Fix: []string{
			"Inspect Failure.Details.LogPath when present; --debug includes a redacted tunnel log tail.",
			"Check the executable, local environment, and tunnel endpoint for the reported stage.",
		},
	},
	TunnelReadyTimeout: {
		Kind: KindTimeout, ExitCode: ExitGenericError, Scope: TunnelParent,
		Meaning: "The background tunnel could not report readiness. Failure.Details.Stage identifies the observed start, exit, protocol, or wait boundary.",
		Fix: []string{
			"Inspect Failure.Details.LogPath when present; --debug includes a redacted tunnel log tail.",
			"Check the executable, local environment, and tunnel endpoint for the reported stage.",
		},
	},
	TunnelStartFailed: {
		Kind: KindGenericError, ExitCode: ExitGenericError, Scope: TunnelParent,
		Meaning: "The background tunnel could not report readiness. Failure.Details.Stage identifies the observed start, exit, protocol, or wait boundary.",
		Fix: []string{
			"Inspect Failure.Details.LogPath when present; --debug includes a redacted tunnel log tail.",
			"Check the executable, local environment, and tunnel endpoint for the reported stage.",
		},
	},
	UnimplementedCommand: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A generated command exists in the command tree but does not have an implementation hook.",
		Fix:     []string{"Update the CLI implementation so the generated command has a runtime hook."},
	},
	UnknownMCPName: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "A header or credential names an MCP server that no --mcp declares.",
		Fix:     []string{"Declare the MCP server with --mcp before referencing it."},
	},
	UnknownRequestField: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The command line arguments or input JSON are invalid.",
		Fix: []string{
			"agr schema -o json",
			"Review the command help and retry with valid flags or request fields.",
		},
	},
	UnsupportedLanguage: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "The selected execution language is not supported.",
		Fix:     []string{"Use one of: python, javascript, typescript, r, java, bash."},
	},
	UnsupportedOutput: {
		Kind: KindUsage, ExitCode: ExitUsage, Scope: WithoutJSON,
		Meaning: "The requested output mode is not supported by this command.",
		Fix: []string{
			"Use -o text, or -o ndjson/--stream where the command streams events.",
			"Run: agr schema <command> -o json",
		},
	},
	UnusedMCPCredential: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "An MCP credential was provided but no header uses ${credential}.",
		Fix:     []string{"Add a header using ${credential} or drop the credential."},
	},
	UpdateCheckFailed: {
		Kind: KindGenericError, ExitCode: ExitGenericError,
		Meaning: "The CLI could not fetch the latest release version.",
		Fix: []string{
			"Check network connectivity and retry.",
			"Run: agr status",
		},
	},
	Usage: {
		ExplainOnly: true,
		Kind:        KindUsage, ExitCode: ExitUsage, Scope: AllCommands,
		Meaning: "The command line arguments, flags, or input are invalid.",
		Fix: []string{
			"Run: agr schema -o json",
			"Review the command help and retry with valid flags or arguments.",
		},
	},
	WaitFailed: {
		ToolHint: "Inspect Failure.Details.LastStatus and StatusReason before retrying.",
		Kind:     KindGenericError, ExitCode: ExitGenericError,
		Meaning: "The awaited resource finished in a failed state. Failure.Details includes LastStatus and, when available, StopReason for instances or StatusReason for tools.",
		Fix:     []string{"Use the matching get command to check the failure reason, fix the cause, then retry."},
	},
	WaitPreempted: {
		ToolHint: "Another operation changed the resource state. Check its current status before retrying.",
		Kind:     KindConflict, ExitCode: ExitConflict,
		Meaning: "Another operation superseded the awaited one. Failure.Details includes LastStatus and, when available, StopReason for instances or StatusReason for tools.",
		Fix:     []string{"Inspect the resource to see which operation took effect, then retry if needed."},
	},
	WaitRequiresPublish: {
		Kind: KindUsage, ExitCode: ExitUsage,
		Meaning: "--wait was used on a revision create command without --publish.",
		Fix:     []string{"Add --publish, or drop --wait."},
	},
	WaitTimeout: {
		ToolHint: "The operation may still be running. Check the current resource status before retrying.",
		Kind:     KindTimeout, ExitCode: ExitTimeout, Retryable: false,
		Meaning: "Polling a resource did not reach the awaited state before the wait budget expired. For mutating commands with --wait, Failure.Retryable is false; when returned, Data and Meta.Effects preserve the confirmed resource, and Failure.Details carries ResourceType, ResourceId, Operation, LastStatus, Attempts and Elapsed (plus command-specific identifiers such as HarnessId when present). For read-only get --wait commands, Failure.Retryable is true.",
		Fix: []string{
			"Check the resource with its get or list command, for example agr instance get <instance-id> --wait or agr instance list, using Data, Meta.Effects, or Failure.Details.ResourceId.",
			"Do not re-submit a create or mutation command until you confirm the remote resource state.",
		},
	},
	WebReadyFailed: {
		Kind: KindNetwork, ExitCode: ExitNetwork, ExitCodeVaries: true,
		AlternateKinds: []string{KindAuthOrPermission},
		Meaning:        "The native Web console did not answer readiness with HTTP 200, or the readiness request failed. Failure.Details carries the observed HTTPStatus when one was received. HTTP 401 or 403 reports kind=auth (exit 4); every other readiness failure reports kind=network (exit 1).",
		Fix: []string{
			"Check Deployment and instance health, then retry 'agr harness web'.",
			"Use --no-open to print the URL without the readiness wait.",
		},
	},
	WebReadyTimeout: {
		Kind: KindTimeout, ExitCode: ExitTimeout,
		Meaning: "The native Web console did not become ready within --timeout.",
		Fix: []string{
			"Raise --timeout, or check Deployment and instance health before retrying.",
			"Use --no-open to skip the readiness wait.",
		},
	},
}

// Lookup returns an independent copy of the definition.
func Lookup(code Code) (Definition, bool) {
	def, ok := registry[code]
	def.AlternateKinds = slices.Clone(def.AlternateKinds)
	def.Fix = slices.Clone(def.Fix)
	def.Related = slices.Clone(def.Related)
	return def, ok
}

// LookupEmittable returns only definitions that may appear in a failure.
func LookupEmittable(code Code) (Definition, bool) {
	def, ok := Lookup(code)
	if !ok || def.ExplainOnly {
		return Definition{}, false
	}
	return def, true
}

// Has reports whether code is registered, including explanation-only aliases.
func Has(code Code) bool {
	_, ok := registry[code]
	return ok
}

// NormalizeExplainCode maps numeric shell exit codes to their explanation aliases.
func NormalizeExplainCode(code string) Code {
	switch code {
	case "0":
		return Success
	case "1":
		return Error
	case "2":
		return Usage
	case "4":
		return Auth
	case "255":
		return RemoteExecutionFailed
	default:
		return Code(code)
	}
}
