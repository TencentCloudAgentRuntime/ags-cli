// Package cli owns the top-level Cobra command tree, process-wide flags,
// output envelopes, and compatibility helpers used by command modules.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/updatecheck"
)

var (
	cfgFile          string
	outputFmt        string
	showVersion      bool
	region           string
	domain           string
	cloudEndpoint    string
	secretID         string
	secretKey        string
	tokenFlag        string
	jqExpr           string
	jqPreflightErr   error
	compiledJQExpr   string
	compiledJQ       *output.CompiledJQ
	nonInteractive   bool
	noColor          bool
	debugFlag        bool
	debugLogFlag     string
	configInitErr    error
	configBasicsErr  error
	configCommandErr error
	configuredOutput string
)

// configInitLoader loads configuration from defaults, file, and environment.
// It is injectable so tests can count how often a single command run reaches
// the filesystem.
var configInitLoader = config.Init

var rootCmd = &cobra.Command{
	Use:           "agr",
	Short:         "AGR CLI - Agent Runtime Command Line Interface",
	SilenceUsage:  true,
	SilenceErrors: true,
	Long: `AGR CLI is the command-line interface for Tencent Cloud Agent Runtime (AGR).

Create sandbox instances, execute code, manage tools and API keys.
Run 'agr doctor' to diagnose configuration issues.`,
	Example: exampleBlocks(
		`tool_id=$(agr tool create --tool-name "quickstart-code-$(date +%s)-$$" --tool-type code-interpreter --network-configuration '{"NetworkMode":"SANDBOX"}' -o json --jq '.Data.ToolId')
instance_id=$(agr instance create --tool-id "$tool_id" -o json --jq '.Data.InstanceId')
agr instance code run "$instance_id" -c "print('Hello, World!')"
agr instance delete "$instance_id" --ignore-not-found
agr tool delete "$tool_id"`,
		"agr status",
		"agr doctor",
	),
	RunE: func(cmd *cobra.Command, args []string) error {
		if showVersion {
			return Wrap("version", versionFn)(cmd, args)
		}
		if isJSON() {
			return renderJSONSchemaEnvelope("schema", cmd, []string{})
		}
		return cmd.Help()
	},
}

func init() {
	cobra.OnInitialize(initConfig)
	cmdtree.ApplyUsageTemplate(rootCmd)
	rootCmd.SetHelpCommand(newHelpCommand())

	defaultHelp := rootCmd.HelpFunc()
	rootCmd.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		// Cobra has already parsed the persistent flags, including when the
		// help command delegates to a topic's Help method.
		initConfig()
		helpFlag, _ := cmd.Flags().GetBool("help")
		if helpFlag && canonicalCommandID(cmd) == "help" {
			if _, err := findHelpTopic(cmd.Root(), cmd.Flags().Args()); err != nil {
				exitWithDebugLog(renderCommandError(cmd, "help", err, nil))
			}
		}
		flags := cmd.Root().PersistentFlags()
		hasJQ := jqExpr != "" || flags.Changed("jq")

		if hasJQ && !hasExplicitJSONOutput(cmd) {
			fmt.Fprintln(ios.ErrOut, "Error: --jq can only be used with explicit -o json")
			exitWithDebugLog(output.ExitUsage)
		}
		if effectiveOutput() == "ndjson" {
			fmt.Fprintln(ios.ErrOut, "Error: -o ndjson is not supported with --help")
			exitWithDebugLog(output.ExitUsage)
		}

		directMCP := false
		if cmd == mcpGroup || cmd == serveCmd {
			target, _, _ := findTarget(os.Args[1:])
			directMCP = mcpIntent(os.Args[1:], target)
		}
		if directMCP && !flags.Changed("output") {
			defaultHelp(cmd, args)
			return
		}
		if effectiveOutput() == "json" {
			if err := renderJSONHelp(cmd); err != nil {
				if directMCP {
					exitWithDebugLog(writeMCPFailure("help", err))
				}
				exitWithDebugLog(renderCommandError(cmd, "help", err, nil))
			}
			return
		}
		defaultHelp(cmd, args)
	})

	rootCmd.PersistentPreRunE = persistentPreRun
	rootCmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		// Cobra stopped parsing before it could apply the final rendering flags.
		applyRawErrorFlags(parseRawArgs(os.Args[1:], true))
		// Integer flag parsing precedes the list handler's request validation.
		var invalid *pflag.InvalidValueError
		if canonicalCommandID(cmd) == "pre-cache-image-task.list" && errors.As(err, &invalid) {
			switch invalid.GetFlag().Name {
			case "offset", "limit":
				return output.NewUsageError("INVALID_PAGINATION", err.Error(), "Use an integer offset >= 0 and a limit from 1 to 100.").WithCause(err)
			}
		}
		var cliErr *output.CLIError
		if errors.As(err, &cliErr) {
			return err
		}
		return &cobraFlagUsageError{err}
	})

	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default is $HOME/.agr/config.toml)")
	rootCmd.PersistentFlags().StringVarP(&outputFmt, "output", "o", "", "output format: text, json, or ndjson")
	rootCmd.Flags().BoolVarP(&showVersion, "version", "v", false, "Print version information")
	rootCmd.PersistentFlags().StringVar(&region, "region", "", "Region for API access (default: ap-guangzhou)")
	rootCmd.PersistentFlags().StringVar(&domain, "domain", "", "Data-plane base domain (default: tencentags.com)")
	rootCmd.PersistentFlags().StringVar(&cloudEndpoint, "cloud-endpoint", "", "Control-plane API endpoint (default: ags.tencentcloudapi.com)")
	rootCmd.PersistentFlags().StringVar(&secretID, "secret-id", "", "Tencent Cloud SecretID")
	rootCmd.PersistentFlags().StringVar(&secretKey, "secret-key", "", "Tencent Cloud SecretKey")
	rootCmd.PersistentFlags().StringVar(&tokenFlag, "token", "", "Tencent Cloud STS session token")
	rootCmd.PersistentFlags().StringVar(&jqExpr, "jq", "", "jq expression (only with -o json)")
	rootCmd.PersistentFlags().BoolVar(&nonInteractive, "non-interactive", false, "Disable interactive behaviors")
	rootCmd.PersistentFlags().BoolVar(&noColor, "no-color", false, "Disable ANSI color output")
	rootCmd.PersistentFlags().BoolVar(&debugFlag, "debug", false, "Write bounded diagnostics to stderr and full redacted logs to $HOME/.agr/logs/agr-*.log")
	rootCmd.PersistentFlags().StringVar(&debugLogFlag, "debug-log", "", "Append full redacted debug logs to this file (enables --debug)")
	rootCmd.PersistentFlags().BoolVar(&generateSkeleton, "generate-skeleton", false, "print an empty JSON request skeleton for request-based commands")
	registerBuiltinSchemaDef(command.Def{
		Spec: command.Spec{
			ID:                  "help",
			SkipConfigPreflight: true,
			Path:                []string{"help"},
			Use:                 "help [command]",
			Short:               "Help about any command",
			Args:                []command.ArgSpec{{Name: "command", Repeatable: true}},
			SupportsJSON:        true,
		},
		Source: command.SourceBuiltin,
	})
}

func preflight(err *output.CLIError) *output.CLIError {
	err.Failure.MarkPreflight()
	return err
}

func persistentPreRun(cmd *cobra.Command, _ []string) error {
	jqPreflightErr = nil
	if jqExpr != "" && !hasExplicitJSONOutput(cmd) {
		return preflight(output.NewUsageError("JQ_REQUIRES_JSON", "--jq can only be used with explicit -o json", "Add -o json, for example: agr status -o json --jq '.Data'."))
	}
	// Groups delegate to Help, which renders filter errors under the help ID.
	// The root and all leaves must validate the filter before running.
	if cmd == rootCmd || !cmd.HasSubCommands() {
		compiled, err := output.CompileJQ(jqExpr)
		if err != nil {
			jqPreflightErr = preflight(output.NewUsageError("INVALID_JQ_EXPRESSION", err.Error(), jqCompileHint).WithCause(err))
			return jqPreflightErr
		}
		compiledJQExpr, compiledJQ = jqExpr, compiled
	}
	if generateSkeleton && !supportsSkeleton(canonicalCommandID(cmd)) {
		return preflight(output.NewUsageError("SKELETON_UNSUPPORTED", "--generate-skeleton is only supported for request-based commands", "Run: agr schema -o json"))
	}
	if effectiveOutput() == "ndjson" && !isNDJSONAllowedCommand(cmd) {
		return invalidNDJSONOutputError(cmd)
	}
	if shouldSkipConfigPreflight(cmd) {
		return nil
	}
	if configCommandErr != nil {
		return configCommandErr
	}
	if cmd == rootCmd && showVersion {
		return nil
	}
	if configInitErr != nil {
		return configInitErr
	}
	if configBasicsErr != nil {
		return configBasicsErr
	}
	return nil
}

func newHelpCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "help [command]",
		Short:   "Help about any command",
		Long:    "Help provides help for any command in the application.",
		Example: exampleBlocks("agr help instance create", "agr help schema"),
		Args:    cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := findHelpTopic(cmd.Root(), args)
			if err != nil {
				return err
			}
			return target.Help()
		},
	}
}

func findHelpTopic(root *cobra.Command, topics []string) (*cobra.Command, error) {
	target, remaining, err := root.Find(topics)
	if err == nil && len(remaining) == 0 {
		if err := materialize(target); err != nil {
			return nil, err
		}
		target.InitDefaultHelpFlag()
		return target, nil
	}
	hint := fmt.Sprintf("Run '%s --help' to see available commands.", root.CommandPath())
	return nil, output.NewUsageError("INVALID_USAGE",
		fmt.Sprintf("Unknown help topic [%s]", strings.Join(topics, " ")), hint)
}

func renderJSONHelp(cmd *cobra.Command) error {
	cmdID := canonicalCommandID(cmd)
	if cmdID == "" {
		return renderJSONSchemaEnvelope("help", cmd, nil)
	}
	return renderJSONSchemaEnvelope("help", cmd, []string{cmdID})
}

// Execute initializes IO/configuration and runs the root Cobra command.
func Execute() {
	if code := execute(); code != 0 {
		os.Exit(code)
	}
}

var previousCommand *cobra.Command

// Cobra and pflag retain values, Changed bits and the inherited context.
// Only the previous target and root can have been parsed. Leave the other
// nodes (including unmaterialized siblings) alone.
func resetInvocation(cmd *cobra.Command) error {
	reset := func(f *pflag.Flag) {
		_ = f.Value.Set(f.DefValue)
		f.Changed = false
	}
	rootCmd.Flags().VisitAll(reset)
	if cmd == rootCmd {
		return nil
	}
	if cmd.Name() == cobra.ShellCompRequestCmd {
		rootCmd.RemoveCommand(cmd)
		return nil
	}
	if canonicalCommandID(cmd) == "mcp.serve" {
		cmd.ResetFlags()
		return cmdtree.RegisterLeafFlags(cmd, serveSpec)
	}
	if def, ok := commandRegistry.Lookup(canonicalCommandID(cmd)); ok {
		// Array flags also have private append state. Recreate just the local
		// flag set, keeping the already installed Args and RunE wrappers.
		cmd.ResetFlags()
		return cmdtree.RegisterLeafFlags(cmd, def.Spec)
	}
	cmd.LocalNonPersistentFlags().VisitAll(reset)
	return nil
}

func execute() int {
	jqPreflightErr = nil
	compiledJQExpr, compiledJQ = "", nil
	initIOStreams()
	closeSecrets := startSecretScope()
	defer closeSecrets()
	if previousCommand != nil {
		if err := resetInvocation(previousCommand); err != nil {
			fmt.Fprintln(ios.ErrOut, err)
			return 1
		}
	}

	args := os.Args[1:]
	raw := parseRawArgs(args, true)
	switch raw.commandToken() {
	case cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		raw.buildErr = MaterializeAll()
	}
	if raw.buildErr != nil {
		fmt.Fprintf(ios.ErrOut, "failed to build command tree: %v\n", raw.buildErr)
		return 1
	}
	// Raw-argument values are applied before Cobra parses, so "explicitly set"
	// must be tracked here rather than read from PersistentFlags().Changed.
	cloudEndpointExplicit = false
	debugFlagExplicit = false
	applyRawGlobalArgs(raw)

	// Config deduplication and the offline fast path apply to one command run
	// only, so they can never leak a stale configuration into a later in-process
	// Execute() (tests re-run commands in the same process).
	execConfigScopeActive = true
	execConfigLoaded = false
	execConfigSkipDiskRead = canSkipConfigDiskRead(raw)
	defer func() {
		execConfigScopeActive = false
		execConfigLoaded = false
		execConfigSkipDiskRead = false
	}()

	initConfig()
	// Cobra only propagates the root context on the first execution.
	if raw.target != rootCmd && rootCmd.Context() != nil {
		raw.target.SetContext(rootCmd.Context())
	}
	if mcpIntent(args, raw.target) {
		return executeMCP(raw)
	}
	preview := apimeta.ActiveChannel() == apimeta.Preview
	startDebugLog()
	defer closeDebugLog()
	if previewEnvErr != nil {
		id := raw.startupCommandID()
		if !channelIndependent(id) {
			return renderCommandError(raw.target, id, previewEnvErr, nil)
		}
	}
	// Emit once before Cobra branches into help, errors or RunE.
	if preview && !isJSON() && !isNDJSON() && !suppressPreviewWatermark(raw) {
		fmt.Fprintln(ios.ErrOut, "[PREVIEW]", output.PreviewNotice)
	}
	// Fire off non-blocking background update check (skip for version/update
	// commands, non-interactive mode, and JSON output).
	var updateCh <-chan *updatecheck.Result
	if shouldRunUpdateCheck(args, raw) {
		updateCh = updatecheck.Start(Version)
	}

	cmd, err := rootCmd.ExecuteC()
	previousCommand = cmd
	if err != nil {
		// Cobra reports an unknown command before it can invoke the help callback.
		if raw.findErr != nil && raw.parseErr == nil && raw.flagValue("output") == "json" && raw.hasEnabledHelpFlag() {
			return renderCommandError(cmd, "help", err, updateCh)
		}
		return renderCommandError(cmd, commandIDForJSONError(cmd, raw), err, updateCh)
	}

	printUpdateNotice(updateCh)
	return 0
}

// shouldRunUpdateCheck returns false for commands that should not trigger
// a background update check (to avoid infinite loops or noisy output).
// It strips leading global flags (--config, -o, etc.) to find the real
// subcommand token.
func shouldRunUpdateCheck(args []string, raw rawArgs) bool {
	if nonInteractive {
		return false
	}
	// Also skip when JSON output is requested (the notice would never print
	// anyway, but skipping the goroutine avoids unnecessary network I/O).
	if raw.flagValue("output") == "json" {
		return false
	}
	// Find the first positional token (skip flags and their values).
	cmd := raw.commandToken()
	switch cmd {
	case "version", "help", "update":
		return false
	}
	// When no subcommand is found (cmd == ""), the user may have passed
	// --version/-v/--help/-h, which commandToken skips as flags.
	// Only scan for these flags when there's no positional subcommand to
	// avoid false positives from subcommand arguments that happen to match.
	if cmd == "" {
		if raw.hasEnabledHelpFlag() {
			return false
		}
		for _, arg := range args {
			switch arg {
			case "--version", "-v":
				return false
			}
		}
	}
	return true
}

// commandToken returns the first positional argument (the subcommand name).
func (raw rawArgs) commandToken() string {
	tokens := raw.commandTokens()
	if len(tokens) > 0 {
		return tokens[0]
	}
	return ""
}

// ClassifyCLIError returns the same sanitized failure as the CLI wrapper.
func ClassifyCLIError(err error) *output.CLIError {
	return cliDiagnosticDeps().Classify(err)
}

func classifyWithUsage(err error) *output.CLIError {
	cliErr := client.ClassifyError(err)
	if cliErr == nil {
		return output.ClassifyError(err)
	}
	if cliErr.ExitCode == output.ExitGenericError && isCobraUsageError(err) {
		cliErr = output.NewUsageError("INVALID_USAGE", err.Error(), "Run 'agr --help' or 'agr schema -o json' to inspect valid commands and flags.").WithCause(err)
	}
	return cliErr
}

// commandSpecificUsageHint returns a tailored hint for removed commands and unknown-flag usage
// errors on commands where the generic --help pointer is too vague to be
// actionable. Returns "" when no command-specific hint applies.
func commandSpecificUsageHint(cmd *cobra.Command, err error) string {
	if cmd == nil || err == nil {
		return ""
	}
	msg := err.Error()
	if tail, ok := strings.CutPrefix(msg, "unknown command \""); ok {
		name, _, _ := strings.Cut(tail, "\"")
		if cmd.Parent() != nil {
			name = canonicalCommandID(cmd) + "." + name
		}
		return apimeta.MigrationHintFor(name)
	}
	if !strings.Contains(msg, "unknown flag") && !strings.Contains(msg, "unknown shorthand") {
		return ""
	}
	switch canonicalCommandID(cmd) {
	case "instance.file.upload":
		return "upload uses positional paths; use: agr instance file upload <instance-id> <local-path|-> <remote-path>"
	case "instance.file.download":
		return "download uses positional paths; use: agr instance file download <instance-id> <remote-path> <local-path|->"
	}
	return ""
}

func reportStdoutFailure(cmdID string, effects []output.Effect, updateCh <-chan *updatecheck.Result) int {
	failure := sanitizeFailure(&output.Failure{
		Code: "INTERNAL_ERROR", Kind: output.KindGenericError,
		Message: "Failed to write command output.",
		Details: map[string]any{"Path": "stdout"},
	})
	if len(effects) > 0 {
		failure.Hint = "One or more mutations were accepted before stdout write failed. Inspect the confirmed effects and verify remote state before retrying."
		writeConfirmedEffects(effects)
	}
	output.CheckFailure(cmdID, failure)
	writeFailureText(ios.ErrOut, failure)
	printUpdateNotice(updateCh)
	return output.ExitGenericError
}

func renderCommandError(cmd *cobra.Command, cmdID string, err error, updateCh <-chan *updatecheck.Result) int {
	debugError(err)
	var writeErr *stdoutWriteError
	if errors.As(err, &writeErr) {
		return reportStdoutFailure(cmdID, writeErr.effects, updateCh)
	}
	var envDone *envelopeAlreadyWritten
	if errors.As(err, &envDone) {
		printUpdateNotice(updateCh)
		return envDone.code
	}
	var cliErr *output.CLIError
	switch sanitized := err.(type) {
	case *sanitizedCLIError:
		cliErr = sanitized.CLIError
	case *jqErrorWithEffects:
		cliErr = sanitized.CLIError
	default:
		cliErr = ClassifyCLIError(err)
	}
	if cliErr != nil && cliErr.Failure != nil && cliErr.Failure.Code == "INVALID_USAGE" {
		if hint := commandSpecificUsageHint(cmd, err); hint != "" {
			cliErr.Failure.Hint = hint
		}
	}
	if isJSON() {
		env := output.NewFailedEnvelope(cmdID, withIdempotencyHint(cmdID, cliErr.Failure), config.GetBackend(), 0)
		errorJQ := jqExpr
		if cliErr.Failure.Code == "INVALID_JQ_EXPRESSION" {
			errorJQ = ""
			var evalErr *jqErrorWithEffects
			if errors.As(err, &evalErr) {
				env.Meta.Effects = evalErr.effects
			}
		}
		renderErr := renderEnvelope(ios.Out, env, errorJQ)
		var jqErr *output.JQError
		if errors.As(renderErr, &jqErr) {
			cliErr = jqUsageError(jqErr)
			jqEnv := output.NewFailedEnvelope(cmdID, cliErr.Failure, config.GetBackend(), 0)
			renderErr = renderEnvelope(ios.Out, jqEnv, "")
		}
		if renderErr != nil {
			debugError(renderErr)
			var outputErr *output.OutputWriteError
			if errors.As(renderErr, &outputErr) {
				return reportStdoutFailure(cmdID, env.Meta.Effects, updateCh)
			}
			failure := ClassifyCLIError(renderErr).Failure
			output.CheckFailure(cmdID, failure)
			writeFailureText(ios.ErrOut, failure)
			printUpdateNotice(updateCh)
			return output.ExitGenericError
		}
		printUpdateNotice(updateCh)
		return cliErr.ExitCode
	}
	failure := withIdempotencyHint(cmdID, cliErr.Failure)
	output.CheckFailure(cmdID, failure)
	writeFailureText(ios.ErrOut, failure)
	printUpdateNotice(updateCh)
	return cliErr.ExitCode
}

// printUpdateNotice suppresses notices in non-interactive and JSON output.
func printUpdateNotice(updateCh <-chan *updatecheck.Result) {
	if updateCh == nil || nonInteractive || isJSON() {
		return
	}
	updatecheck.PrintNotice(ios.ErrOut, updateCh)
}

// writeFailureText renders a Failure to a human-readable, line-per-field
// stderr block. Code/Message/RequestId are surfaced uniformly so all three
// service-side identifiers needed for a TencentCloud support handoff appear
// on their own labeled line. Hint and Retryable follow when present.
func writeFailureText(w io.Writer, failure *output.Failure) {
	if failure == nil {
		return
	}
	fmt.Fprintf(w, "Error: %s\n", failure.Message)
	if failure.Code != "" {
		fmt.Fprintf(w, "Code: %s\n", failure.Code)
	}
	if requestID := failureRequestID(failure); requestID != "" {
		fmt.Fprintf(w, "RequestId: %s\n", requestID)
	}
	if logPath, ok := failure.Details["LogPath"].(string); ok && logPath != "" {
		fmt.Fprintf(w, "LogPath: %s\n", logPath)
	}
	for _, field := range []string{
		"Stage", "Operation", "Program", "Path", "Field", "Endpoint", "HTTPStatus", "ConnectCode", "TimeoutMs", "ExitCode", "Line", "Column",
		"PagesFetched", "ItemsFetched", "TotalPages", "FailedOffset", "FailedBatch", "MaxPages", "TotalCount",
	} {
		if value, ok := failure.Details[field]; ok {
			fmt.Fprintf(w, "%s: %v\n", field, value)
		}
	}
	// JSON consumers can read Hint independently. Text shows the command on its own Fix line.
	hint := failure.Hint
	if failure.Fix != "" {
		hint = strings.Replace(hint, " Run '"+failure.Fix+"'.", "", 1)
	}
	if hint != "" {
		fmt.Fprintf(w, "Hint: %s\n", hint)
	}
	if hint, ok := failure.Details["FilterHint"].(string); ok && hint != "" && hint != failure.Hint {
		fmt.Fprintf(w, "FilterHint: %s\n", hint)
	}
	if failure.Fix != "" {
		fmt.Fprintf(w, "Fix: %s\n", failure.Fix)
	}
	if failure.Retryable {
		fmt.Fprintln(w, "Retryable: yes")
	}
	// Auto-suggest "agr explain" for non-usage errors with a known code.
	if failure.Code != "" && failure.Kind != output.KindUsage && !strings.EqualFold(failure.Fix, "agr explain "+failure.Code) {
		fmt.Fprintf(w, "\n  → Use \"agr explain %s\" for fix suggestions.\n", failure.Code)
	}
}

func failureRequestID(failure *output.Failure) string {
	if failure == nil || failure.Details == nil {
		return ""
	}
	requestID, ok := failure.Details["RequestId"].(string)
	if !ok {
		return ""
	}
	return requestID
}

func renderJSONSchemaEnvelope(commandID string, cmd *cobra.Command, args []string) error {
	start := time.Now()
	result, err := schemaFn(cmd, args)
	dm := time.Since(start).Milliseconds()

	if err != nil {
		cliErr := ClassifyCLIError(err)
		failure := &CmdResult{Failure: cliErr.Failure, diagnosticsSanitized: true}
		if renderErr := renderEnvelope(ios.Out, buildEnvelope(commandID, failure, dm), jqExpr); renderErr != nil {
			return classifyEnvelopeRenderError(renderErr)
		}
		return &envelopeAlreadyWritten{code: cliErr.ExitCode, cause: err}
	}

	if result == nil {
		return nil
	}

	if renderErr := renderEnvelope(ios.Out, buildEnvelope(commandID, result, dm), jqExpr); renderErr != nil {
		return classifyEnvelopeRenderError(renderErr)
	}
	if result.ExitCode != 0 {
		return &envelopeAlreadyWritten{code: result.ExitCode, cause: resultDiagnosticCause(result)}
	}
	return nil
}

func effectiveOutput() string {
	if outputFmt != "" {
		return outputFmt
	}
	if configCommandErr != nil {
		return "text"
	}
	return config.GetOutput()
}

func canonicalCommandID(cmd *cobra.Command) string {
	var parts []string
	for c := cmd; c != nil && c.Parent() != nil; c = c.Parent() {
		parts = append([]string{c.Name()}, parts...)
	}
	return strings.Join(parts, ".")
}

func commandIDForJSONError(cmd *cobra.Command, raw rawArgs) string {
	if cmdID := canonicalCommandID(cmd); cmdID != "" {
		return cmdID
	}
	return raw.inferRequestedCommandID()
}

func (raw rawArgs) startupCommandID() string {
	// Help and version describe the selected channel, including when
	// Cobra found a recovery command on the path.
	if raw.hasEnabledHelpFlag() {
		return "help"
	}
	if version, _ := strconv.ParseBool(raw.flagValue("version")); version {
		return "version"
	}
	if id := canonicalCommandID(raw.target); id != "" {
		return id
	}
	// Only a resolved command can opt in to recovery. Preserve the
	// requested label for preview-only commands and shell completion.
	id := raw.inferRequestedCommandID()
	if channelIndependent(id) {
		return "agr"
	}
	return id
}

func (raw rawArgs) inferRequestedCommandID() string {
	if id := canonicalCommandID(raw.target); raw.findErr == nil && id != "" {
		return id
	}
	commands := raw.commandTokens()
	if len(commands) == 0 {
		return "agr"
	}
	switch commands[0] {
	case "help", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		return commands[0]
	}
	id := strings.Join(commands, ".")
	if id == serveSpec.ID {
		return "agr"
	}
	return id
}

func suppressPreviewWatermark(raw rawArgs) bool {
	tokens := raw.commandTokens()
	if len(tokens) == 0 {
		return false
	}
	switch tokens[0] {
	case cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		return true
	case "completion":
		// Completion accepts its shell after --. Other command lookups
		// must still ignore remote arguments past the separator.
		tokens = slices.Concat(tokens, raw.postDash)
		if raw.hasEnabledHelpFlag() || raw.parseErr != nil || len(tokens) != 2 {
			return false
		}
		switch tokens[1] {
		case "bash", "zsh", "fish", "powershell":
			return true
		}
		return false
	default:
		return false
	}
}

type rawArgs struct {
	target      *cobra.Command
	flags       []rawFlag
	positionals []string
	postDash    []string
	buildErr    error
	findErr     error
	parseErr    error
}

func (raw rawArgs) commandTokens() []string {
	if id := canonicalCommandID(raw.target); id != "" {
		return append(strings.Split(id, "."), raw.positionals...)
	}
	return raw.positionals
}

type rawFlag struct {
	name  string
	value string
}

// findTarget lets Cobra resolve the path. A help flag before a subcommand
// can look like a value-taking flag until its group has been visited. Retry
// Find after teaching newly reached groups about -h, without touching siblings.
func findTarget(args []string) (*cobra.Command, []string, error) {
	rootCmd.InitDefaultHelpCmd()
	rootCmd.InitDefaultHelpFlag()
	for {
		target, remaining, err := rootCmd.Find(args)
		retry := false
		for c := target; c != rootCmd; c = c.Parent() {
			if c.HasSubCommands() && c.Flags().Lookup("help") == nil {
				c.InitDefaultHelpFlag()
				retry = true
			}
		}
		if !retry {
			return target, remaining, err
		}
	}
}

// parseRawArgs reads flag occurrences without changing the live flag values.
// Cobra resolves the command path, then pflag parses exactly the remaining args.
func parseRawArgs(args []string, allowUnknown bool) rawArgs {
	target, remaining, findErr := findTarget(args)
	raw := rawArgs{target: target, findErr: findErr}
	if err := materialize(target); err != nil {
		raw.buildErr = err
		return raw
	}
	target.InitDefaultHelpFlag()
	flags := pflag.NewFlagSet("raw", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	addFlag := func(flag *pflag.Flag) {
		flags.AddFlag(&pflag.Flag{
			Name:        flag.Name,
			Shorthand:   flag.Shorthand,
			NoOptDefVal: flag.NoOptDefVal,
			Value:       rawFlagValue{name: flag.Name, flags: &raw.flags},
		})
	}
	target.Flags().VisitAll(addFlag)
	// --version is local to the root. Recognize it for startup diagnostics
	// on subcommand paths too, without changing Cobra's flag set.
	if previewEnvErr != nil && flags.Lookup("version") == nil {
		if version := rootCmd.Flags().Lookup("version"); version != nil {
			flag := *version
			if flag.Shorthand != "" && flags.ShorthandLookup(flag.Shorthand) != nil {
				flag.Shorthand = ""
			}
			addFlag(&flag)
		}
	}
	raw.parseErr = flags.Parse(remaining)
	if allowUnknown && raw.parseErr != nil {
		raw.recoverFlagArgs(flags, remaining)
		return raw
	}
	raw.positionals = flags.Args()
	if dash := flags.ArgsLenAtDash(); dash >= 0 {
		raw.postDash = raw.positionals[dash:]
		raw.positionals = raw.positionals[:dash]
	}
	return raw
}

// recoverFlagArgs salvages flags for error rendering. Treat each token as a
// unit so an unknown shorthand invalidates the entire cluster. Report when
// the first positional could instead be an unknown flag's value.
func (raw *rawArgs) recoverFlagArgs(flags *pflag.FlagSet, args []string) (ambiguous bool) {
	raw.flags = nil
	for len(args) > 0 {
		arg := args[0]
		if arg == "--" {
			return
		}
		if len(arg) <= 1 || arg[0] != '-' {
			raw.positionals = append(raw.positionals, arg)
			args = args[1:]
			continue
		}

		before := len(raw.flags)
		width := 1
		err := flags.Parse(args[:width])
		var missingValue *pflag.ValueRequiredError
		if len(args) > 1 && errors.As(err, &missingValue) {
			// Keep earlier shorthands in the cluster from being counted twice.
			raw.flags = raw.flags[:before]
			width = 2
			err = flags.Parse(args[:width])
		}
		if err != nil {
			raw.flags = raw.flags[:before]
		}
		if len(raw.positionals) == 0 {
			ambiguous = err != nil && !strings.Contains(arg, "=")
		}
		args = args[width:]
	}
	return ambiguous
}

type rawFlagValue struct {
	name  string
	flags *[]rawFlag
}

func (rawFlagValue) String() string { return "" }
func (rawFlagValue) Type() string   { return "string" }

func (v rawFlagValue) Set(value string) error {
	// Leave type validation to Cobra so later flags can still select the
	// output format for a usage error.
	*v.flags = append(*v.flags, rawFlag{name: v.name, value: value})
	return nil
}

func (raw rawArgs) hasEnabledHelpFlag() bool {
	enabled := false
	for _, flag := range raw.flags {
		if flag.name == "help" {
			var err error
			enabled, err = strconv.ParseBool(flag.value)
			if err != nil {
				// Let Cobra diagnose an invalid help value.
				return false
			}
		}
	}
	return enabled
}

func (raw rawArgs) hasFlag(name string) bool {
	return slices.ContainsFunc(raw.flags, func(f rawFlag) bool { return f.name == name })
}

func (raw rawArgs) flagValue(name string) string {
	for _, flag := range slices.Backward(raw.flags) {
		if flag.name == name {
			return flag.value
		}
	}
	return ""
}

func hasExplicitJSONOutput(cmd *cobra.Command) bool {
	return cmd.Root().PersistentFlags().Changed("output") && outputFmt == "json"
}

// A raw --debug value overrides AGR_DEBUG before Cobra parses flags.
var debugFlagExplicit bool

// A raw --cloud-endpoint value is applied before Cobra parses flags, so an
// explicit empty or non-default endpoint must be tracked alongside the value.
var cloudEndpointExplicit bool

func applyRawErrorFlags(raw rawArgs) {
	for _, flag := range raw.flags {
		switch flag.name {
		case "config":
			cfgFile = flag.value
		case "output":
			outputFmt = flag.value
		case "jq":
			jqExpr = flag.value
		}
	}
}

func applyRawGlobalArgs(raw rawArgs) {
	// These values are needed for config, help and diagnostics before Cobra
	// executes the target command.
	applyRawErrorFlags(raw)
	for _, flag := range raw.flags {
		switch flag.name {
		case "secret-id":
			secretID = flag.value
		case "secret-key":
			secretKey = flag.value
		case "token":
			tokenFlag = flag.value
		case "region":
			region = flag.value
		case "domain":
			domain = flag.value
		case "cloud-endpoint":
			cloudEndpoint = flag.value
			cloudEndpointExplicit = true
		case "debug":
			// Invalid values are left for Cobra to reject.
			if value, err := strconv.ParseBool(flag.value); err == nil {
				debugFlag, debugFlagExplicit = value, true
			}
		case "debug-log":
			debugLogFlag = flag.value
			debugFlag = true
		case "no-color":
			if value, err := strconv.ParseBool(flag.value); err == nil {
				noColor = value
			}
		case "non-interactive":
			if value, err := strconv.ParseBool(flag.value); err == nil {
				nonInteractive = value
			}
		case "version":
			if value, err := strconv.ParseBool(flag.value); err == nil {
				showVersion = value
			}
		}
	}
}

func invalidNDJSONOutputError(cmd *cobra.Command) *output.CLIError {
	if !commandSupportsJSON(canonicalCommandID(cmd)) {
		return output.NewUsageError(
			"UNSUPPORTED_OUTPUT",
			"this command does not support -o json or -o ndjson",
			"Use text output for this command, or run 'agr schema -o json' for machine-readable command metadata.",
		)
	}
	return output.NewUsageError(
		"NDJSON_REQUIRES_STREAM",
		"-o ndjson is only supported by streaming commands",
		"Use -o json for a single envelope. Streaming commands include 'instance code run --stream' and 'instance exec --stream'; 'agr schema -o json' lists SupportsNdjson per command.",
	)
}

func commandSupportsJSON(commandID string) bool {
	def, ok := lookupDef(commandID)
	return !ok || def.Spec.SupportsJSON
}

type cobraFlagUsageError struct{ err error }

func (e *cobraFlagUsageError) Error() string { return e.err.Error() }
func (e *cobraFlagUsageError) Unwrap() error { return e.err }

func isCobraUsageError(err error) bool {
	var flagErr *cobraFlagUsageError
	var syntax *pflag.InvalidSyntaxError
	var invalid *pflag.InvalidValueError
	var unknown *pflag.NotExistError
	var missingValue *pflag.ValueRequiredError
	if errors.As(err, &flagErr) || errors.As(err, &syntax) || errors.As(err, &invalid) ||
		errors.As(err, &unknown) || errors.As(err, &missingValue) {
		return true
	}
	// Cobra returns untyped errors for command, argument and flag-group validation.
	msg := err.Error()
	return (strings.HasPrefix(msg, `unknown command "`) && strings.Contains(msg, `" for "`)) ||
		strings.HasPrefix(msg, "unknown command: ") ||
		(strings.HasPrefix(msg, `invalid argument "`) && strings.Contains(msg, `" for "`)) ||
		(strings.HasPrefix(msg, `required flag(s) "`) && strings.HasSuffix(msg, `" not set`)) ||
		(strings.HasPrefix(msg, "if any flags in the group [") && strings.Contains(msg, "] are set ")) ||
		(strings.HasPrefix(msg, "at least one of the flags in the group [") && strings.HasSuffix(msg, "] is required")) ||
		(strings.Contains(msg, " arg(s), received ") || strings.Contains(msg, " arg(s), got ") || strings.Contains(msg, " arg(s), only received ")) &&
			(strings.Contains(msg, "accepts ") || strings.Contains(msg, "requires at least "))
}

func isNDJSONAllowedCommand(cmd *cobra.Command) bool {
	id := canonicalCommandID(cmd)
	if def, ok := lookupDef(id); ok {
		return def.Spec.SupportsNDJSON
	}
	switch id {
	case "instance.code.run", "instance.exec":
		return true
	default:
		return cmd.Annotations[cmdtree.NDJSONAnnotation] == "true"
	}
}

func shouldSkipConfigPreflight(cmd *cobra.Command) bool {
	id := canonicalCommandID(cmd)
	if id == "config" {
		return true
	}
	def, ok := lookupDefIncludingHidden(id)
	return ok && def.Spec.SkipConfigPreflight
}

func initConfig() {
	applyEnvBehaviorFlags()
	if execConfigScopeActive {
		if execConfigLoaded && currentGlobalFlagSnapshot() == execConfigSnapshot {
			// Execute() already ran initConfig(): Cobra's OnInitialize hook and
			// the help callback must not reload the file.
			return
		}
		defer func() {
			execConfigLoaded = true
			execConfigSnapshot = currentGlobalFlagSnapshot()
		}()
	}
	configInitErr = nil
	configBasicsErr = nil
	configCommandErr = nil
	configuredOutput = ""
	config.SetConfigFile(cfgFile)
	// Offline commands with an explicit -o cannot observe anything from
	// ~/.agr/config.toml, so they do not read it at all.
	if !execConfigSkipDiskRead {
		if err := configInitLoader(); err != nil {
			configInitErr = preflight(output.NewUsageError("CONFIG_INIT_FAILED", err.Error(), "Fix the config file path or TOML syntax, then rerun the command.").WithCause(err))
		}
	}

	if secretID != "" {
		config.SetSecretID(secretID)
	}
	if secretKey != "" {
		config.SetSecretKey(secretKey)
	}
	if tokenFlag != "" {
		config.SetToken(tokenFlag)
	}
	if region != "" {
		config.SetRegion(region)
	}
	if domain != "" {
		config.SetDomain(domain)
	}
	if rootCmd.PersistentFlags().Changed("cloud-endpoint") || cloudEndpointExplicit {
		config.SetCloudEndpoint(cloudEndpoint)
	}
	configuredOutput = config.GetOutput()
	if outputFmt == "" && configuredOutput == "ndjson" {
		configCommandErr = preflight(output.NewUsageError(
			"INVALID_CONFIG",
			"ndjson is only supported for streaming when passed explicitly with -o ndjson",
			"Set output to 'text' or 'json' in config/env, or use explicit -o ndjson with 'instance code run --stream' or 'instance exec --stream'.",
		))
	}
	if configInitErr == nil {
		if outputFmt != "" {
			if outputFmt != "text" && outputFmt != "json" && outputFmt != "ndjson" {
				configBasicsErr = preflight(newConfigUsageError(fmt.Errorf("invalid output format: %s (must be 'text', 'json', or 'ndjson')", outputFmt)))
			} else {
				config.SetOutput(outputFmt)
				configuredOutput = outputFmt
			}
		}
		if configBasicsErr == nil {
			if err := config.ValidateBasics(); err != nil {
				configBasicsErr = preflight(newConfigUsageError(err))
			}
		}
	}
}

func applyEnvBehaviorFlags() {
	dumbTerminal := os.Getenv("TERM") == "dumb"
	noColor = noColor || dumbTerminal || os.Getenv("NO_COLOR") != ""
	nonInteractive = nonInteractive || dumbTerminal || os.Getenv("AGR_NON_INTERACTIVE") == "1"
	debugFlag = effectiveDebug()
}

func effectiveDebug() bool {
	return debugFlag || debugLogFlag != "" || (!debugFlagExplicit && os.Getenv("AGR_DEBUG") == "1")
}

// RootCmd returns the configured root cobra command. Maintainer-only
// tools (e.g. cmd/internal/docgen) use this entry point to render
// markdown / man pages without exposing a user-facing `agr docs`
// command (NextPlan §9.5).
func RootCmd() *cobra.Command {
	// Direct Cobra callers (including SetArgs followed by Execute) bypass
	// parseRawArgs, so expose the complete tree at this boundary.
	if err := MaterializeAll(); err != nil {
		panic(err)
	}
	return rootCmd
}

// canSkipConfigDiskRead reports whether this command run does not depend on the
// contents of the config file: an offline command, no --config, and an explicit
// -o so config/env output cannot change what it prints. Nothing else in these
// commands reads region, domain, credentials, or sandbox defaults.
func canSkipConfigDiskRead(raw rawArgs) bool {
	if raw.findErr != nil || raw.parseErr != nil || cfgFile != "" || outputFmt == "" ||
		slices.ContainsFunc(raw.flags, func(flag rawFlag) bool { return flag.name == "config" }) {
		return false
	}
	// Diagnostics print the resolved region/domain/endpoint, so they need the
	// real file values.
	if effectiveDebug() {
		return false
	}
	if raw.hasEnabledHelpFlag() {
		return true
	}
	switch canonicalCommandID(raw.target) {
	case "help", "version", "schema", "explain", "completion":
		return true
	}
	enabled, err := strconv.ParseBool(raw.flagValue("version"))
	return raw.target == rootCmd && err == nil && enabled
}

// globalFlagSnapshot captures the inputs that affect configuration loading and
// overrides. Environment-driven behavior flags are reapplied on every call.
type globalFlagSnapshot struct {
	cfgFile              string
	outputFmt            string
	region               string
	domain               string
	cloudEndpoint        string
	cloudEndpointChanged bool
	secretID             string
	secretKey            string
	tokenFlag            string
	skipDiskRead         bool
}

// executeConfigScope bounds config deduplication to one Execute() invocation.
// Direct rootCmd.ExecuteC() calls in tests stay outside the scope so each
// initConfig() still reloads the file they just wrote or the env they just set.
var (
	execConfigScopeActive  bool
	execConfigLoaded       bool
	execConfigSnapshot     globalFlagSnapshot
	execConfigSkipDiskRead bool
	redactionConfigMu      sync.Mutex
)

// ensureSecretsLoadedForRedaction lazily loads config and credential env vars
// when an error/redaction path runs after an offline command skipped config
// disk reads on startup. Success paths stay zero-disk-read.
func ensureSecretsLoadedForRedaction() {
	redactionConfigMu.Lock()
	defer redactionConfigMu.Unlock()
	if !execConfigScopeActive || !execConfigSkipDiskRead {
		return
	}
	execConfigSkipDiskRead = false
	config.SetConfigFile(cfgFile)
	_ = configInitLoader()
}

func currentGlobalFlagSnapshot() globalFlagSnapshot {
	return globalFlagSnapshot{
		cfgFile:              cfgFile,
		outputFmt:            outputFmt,
		region:               region,
		domain:               domain,
		cloudEndpoint:        cloudEndpoint,
		cloudEndpointChanged: rootCmd.PersistentFlags().Changed("cloud-endpoint") || cloudEndpointExplicit,
		secretID:             secretID,
		secretKey:            secretKey,
		tokenFlag:            tokenFlag,
		skipDiskRead:         execConfigSkipDiskRead,
	}
}
