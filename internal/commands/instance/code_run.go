package instance

import (
	"context"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"

	toolcode "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/code"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/overlay"
)

func codeRunDef() command.Def {
	spec := command.Spec{
		ID:    "instance.code.run",
		Path:  []string{"instance", "code", "run"},
		Use:   "run [instance-id]",
		Short: "Execute code in an instance (existing or temporary)",
		Long: `Execute code in a sandbox instance.

Provide an instance id, or use --create-temp-instance to spin up a
temporary sandbox for this single execution.

Code can be provided as a direct string, from a file, or from stdin.

Supported languages: python (default), javascript, typescript, r, java, bash`,
		Examples: []string{
			`agr instance code run ins-xxxx -c "print('Hello')"`,
			"agr instance code run ins-xxxx -f script.py",
			`echo "print('Hello')" | agr instance code run ins-xxxx`,
			`agr instance code run --create-temp-instance --tool-name my-tool -c "print('hello')"`,
			"agr instance code run --create-temp-instance --tool-id sdt-xxxx -f script.py --cleanup never",
		},
		Args: []command.ArgSpec{
			{Name: "instance-id", Description: "Sandbox instance ID."},
		},
		Flags: []command.FlagSpec{
			{Name: "code", Shorthand: "c", Usage: "Code to execute", Type: command.FlagString},
			{Name: "file", Shorthand: "f", Usage: "File containing code to execute", Type: command.FlagStringArray},
			{Name: "language", Shorthand: "l", Usage: "Programming language (python, javascript, typescript, r, java, bash)", Type: command.FlagString, Default: "python", SchemaType: "enum", Values: []string{"python", "javascript", "typescript", "r", "java", "bash"}},
			{Name: "stream", Shorthand: "s", Usage: "Stream output in real-time", Type: command.FlagBool, IncompatibleWith: []string{"output=json"}, AllowsOutput: []string{"text", "ndjson"}},
			{Name: "create-temp-instance", Usage: "Create a temporary sandbox instance, run, then clean up per --cleanup", Type: command.FlagBool, Workflow: true},
			{Name: "cleanup", Usage: "Cleanup policy for temporary instance: always|success|never", Type: command.FlagString, Default: "always", SchemaType: "enum", Values: []string{"always", "success", "never"}, Workflow: true},
			{Name: "tool-name", Shorthand: "t", Usage: "Tool name for temporary instance", Type: command.FlagString, Workflow: true},
			{Name: "tool-id", Usage: "Tool ID for temporary instance", Type: command.FlagString, Workflow: true},
		},
		SupportsJSON:   true,
		SupportsNDJSON: true,
		Failures:       []string{"MISSING_INSTANCE", "REMOTE_CODE_FAILED", "CONFLICTING_INPUTS", "MISSING_CODE", "UNSUPPORTED_LANGUAGE", "CONFLICTING_FLAGS", "INVALID_CLEANUP", "MISSING_REQUIRED_FLAG", "NDJSON_REQUIRES_STREAM", "STREAM_JSON_CONFLICT"},
		Output: command.OutputSpec{
			Effects:            []string{"update:instance"},
			ConditionalEffects: []string{"create:instance", "delete:instance"},
			DataType:           "RunResult",
			Description:        "Code execution result.",
		},
	}
	return command.Def{
		Spec:   spec,
		Groups: codeGroups(),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					return runCode(ctx, req, deps)
				}),
			}, nil
		},
	}
}

func runCode(ctx context.Context, req command.Request, deps command.Deps) (*command.Result, error) {
	opts := codeOptionsFromRequest(req)
	if err := deps.Globals.ValidateStream(opts.Stream); err != nil {
		return nil, err
	}
	if err := validateRunLanguage(opts.Language); err != nil {
		return nil, err
	}
	codeStr, err := resolvePreflightCodeInput(req, deps, opts)
	if err != nil {
		return nil, err
	}
	if err := deps.Config.Validate(); err != nil {
		return nil, err
	}

	resolved, err := resolveExecutionOverlay(ctx, deps, opts.Overlay, req.Args)
	if err != nil {
		return nil, err
	}
	instanceID := resolved.InstanceID

	if opts.Stream && deps.Globals.IsNDJSON {
		return runCodeStreamNDJSON(ctx, deps, opts, resolved, instanceID, codeStr)
	}
	clients, err := deps.Sandbox(ctx, instanceID)
	if err != nil {
		resolved.CleanupForPreExecutionFailure()
		return executionFailure(deps, resolved, fmt.Errorf("failed to connect to instance %s: %w", instanceID, err))
	}

	runConfig := &toolcode.RunCodeConfig{Language: opts.Language}
	if deps.MaxOutputBytes > 0 {
		runConfig.MaxBufferSize = deps.MaxOutputBytes + 1
	}
	if opts.Stream {
		callbacks := &toolcode.OnOutputConfig{
			OnStdout: func(s string) { fmt.Fprint(deps.IO.Out, s) },
			OnStderr: func(s string) { fmt.Fprint(deps.IO.ErrOut, s) },
		}
		result, err := clients.Code.RunCode(ctx, codeStr, runConfig, callbacks)
		err = output.WithContext(err, map[string]any{"Stage": "remote_execute", "Operation": "code.run", "InstanceId": instanceID})
		if err != nil {
			resolved.Cleanup(false)
			return executionFailure(deps, resolved, err)
		}
		if result.Error != nil {
			fmt.Fprintf(deps.IO.ErrOut, "\n--- error ---\n%s: %s\n", result.Error.Name, result.Error.Value)
			if result.Error.Traceback != "" {
				fmt.Fprintln(deps.IO.ErrOut, result.Error.Traceback)
			}
			resolved.Cleanup(false)
			return &command.Result{StreamDone: true, ExitCode: output.ExitRemoteExecFailed, Failure: output.RemoteCodeFailure()}, nil
		}
		resolved.Cleanup(true)
		return &command.Result{StreamDone: true}, nil
	}

	var callbacks *toolcode.OnOutputConfig
	if deps.Observer != nil {
		report := func(data string) { observe.Emit(ctx, observe.ExecProgress, int64(len(data))) }
		callbacks = &toolcode.OnOutputConfig{OnStdout: report, OnStderr: report}
	}
	result, err := clients.Code.RunCode(ctx, codeStr, runConfig, callbacks)
	err = output.WithContext(err, map[string]any{"Stage": "remote_execute", "Operation": "code.run", "InstanceId": instanceID})
	if err != nil {
		resolved.Cleanup(false)
		return executionFailure(deps, resolved, fmt.Errorf("failed to execute code: %w", err))
	}

	codeData := &output.CodeRunData{
		Stdout:           strings.Join(result.Logs.Stdout, ""),
		Stderr:           strings.Join(result.Logs.Stderr, ""),
		Results:          convertResults(result.Results),
		ExecutionCount:   1,
		ExecutionContext: resolved.ExecContext,
	}

	textFn := func(w io.Writer) {
		for _, line := range result.Logs.Stdout {
			fmt.Fprint(w, line)
		}
		if len(result.Logs.Stderr) > 0 {
			fmt.Fprintln(deps.IO.ErrOut, "\n--- stderr ---")
			for _, line := range result.Logs.Stderr {
				fmt.Fprint(deps.IO.ErrOut, line)
			}
		}
	}

	if result.Error != nil {
		codeData.Error = map[string]any{
			"Name":      result.Error.Name,
			"Value":     result.Error.Value,
			"Traceback": result.Error.Traceback,
		}
		resolved.Cleanup(false)
		return &command.Result{
			Warnings: resolved.CleanupWarnings(),
			Data:     codeData,
			Failure:  output.RemoteCodeFailure(),
			ExitCode: output.ExitRemoteExecFailed,
			Text: func(w io.Writer) {
				textFn(w)
				fmt.Fprintf(deps.IO.ErrOut, "\n--- error ---\n%s: %s\n", result.Error.Name, result.Error.Value)
				if result.Error.Traceback != "" {
					fmt.Fprintln(deps.IO.ErrOut, result.Error.Traceback)
				}
			},
		}, nil
	}

	resolved.Cleanup(true)
	return &command.Result{Warnings: resolved.CleanupWarnings(), Data: codeData, Text: textFn}, nil
}

func runCodeStreamNDJSON(ctx context.Context, deps command.Deps, opts codeOptions, resolved *overlay.ResolvedOverlay, instanceID, codeStr string) (*command.Result, error) {
	nw := output.NewNDJSONWriter(deps.IO.Out, "instance.code.run")
	_ = nw.WriteStarted(map[string]any{"InstanceId": instanceID, "ExecutionContext": resolved.ExecContext})
	clients, err := deps.Sandbox(ctx, instanceID)
	if err != nil {
		cliErr := deps.Classify(err)
		resolved.CleanupForPreExecutionFailure()
		_ = nw.WriteFailed(map[string]any{"ExecutionContext": resolved.ExecContext}, cliErr.Failure)
		return &command.Result{StreamDone: true, ExitCode: cliErr.ExitCode, Failure: cliErr.Failure, Cause: err}, nil
	}
	runConfig := &toolcode.RunCodeConfig{Language: opts.Language}
	callbacks := &toolcode.OnOutputConfig{
		OnStdout: func(s string) { _ = nw.WriteStdout(s) },
		OnStderr: func(s string) { _ = nw.WriteStderr(s) },
	}
	result, err := clients.Code.RunCode(ctx, codeStr, runConfig, callbacks)
	err = output.WithContext(err, map[string]any{"Stage": "remote_execute", "Operation": "code.run", "InstanceId": instanceID})
	if err != nil {
		cliErr := deps.Classify(err)
		resolved.CleanupForPreExecutionFailure()
		_ = nw.WriteFailed(map[string]any{"ExecutionContext": resolved.ExecContext}, cliErr.Failure)
		return &command.Result{StreamDone: true, ExitCode: cliErr.ExitCode, Failure: cliErr.Failure, Cause: err}, nil
	}
	if result.Error != nil {
		resolved.Cleanup(false)
		failure := output.RemoteCodeFailure()
		_ = nw.WriteFailed(
			map[string]any{"Error": map[string]any{"Name": result.Error.Name, "Value": result.Error.Value, "Traceback": result.Error.Traceback}, "ExecutionContext": resolved.ExecContext},
			failure,
		)
		return &command.Result{StreamDone: true, ExitCode: output.ExitRemoteExecFailed, Failure: failure}, nil
	}
	resolved.Cleanup(true)
	_ = nw.WriteCompleted(map[string]any{"ExecutionCount": 1, "ExecutionContext": resolved.ExecContext})
	return &command.Result{StreamDone: true}, nil
}

func resolvePreflightCodeInput(req command.Request, deps command.Deps, opts codeOptions) (string, error) {
	if len(opts.Files) > 0 || opts.Code == "" {
		if err := req.InputSource.RequireLocal(); err != nil {
			return "", err
		}
	}
	input := req.Input(deps)
	stdinProvided := stdinHasData(input, deps)
	sourceCount := 0
	if opts.Code != "" {
		sourceCount++
	}
	if len(opts.Files) > 0 {
		sourceCount++
	}
	if stdinProvided {
		sourceCount++
	}
	if sourceCount > 1 {
		return "", output.NewError(failure.ConflictingInputs, "provide exactly one code source: -c, -f, or stdin", "Use only one of -c/--code, -f/--file, or piped stdin.")
	}
	stdin := io.Reader(nil)
	if stdinProvided {
		stdin = input
	}
	codeStr, err := resolveCodeInput(stdin, opts.Code, opts.Files)
	if err != nil {
		return "", err
	}
	if codeStr == "" {
		return "", output.NewError(failure.MissingCode, "no code provided: use -c, -f, or pipe via stdin", "Provide code with -c/--code, -f/--file, or stdin.")
	}
	return codeStr, nil
}

type codeOptions struct {
	Code     string
	Files    []string
	Language string
	Stream   bool
	Overlay  overlay.OverlayFlags
}

func codeOptionsFromRequest(req command.Request) codeOptions {
	return codeOptions{
		Code:     req.Flags["code"].String,
		Files:    req.Flags["file"].Strings,
		Language: req.Flags["language"].String,
		Stream:   req.Flags["stream"].Bool,
		Overlay: overlay.OverlayFlags{
			CreateTempInstance: req.Flags["create-temp-instance"].Bool,
			Cleanup:            req.Flags["cleanup"].String,
			ToolName:           req.Flags["tool-name"].String,
			ToolID:             req.Flags["tool-id"].String,
		},
	}
}

func validateRunLanguage(language string) error {
	switch language {
	case "python", "javascript", "typescript", "r", "java", "bash":
		return nil
	default:
		return output.NewError(failure.UnsupportedLanguage,
			fmt.Sprintf("unsupported language: %s (must be one of: python, javascript, typescript, r, java, bash)", language),
			"Use one of: python, javascript, typescript, r, java, bash.")
	}
}

func stdinHasData(stdin io.Reader, deps command.Deps) bool {
	if stdin == nil {
		return false
	}
	if sized, ok := stdin.(interface{ Len() int }); ok {
		return sized.Len() > 0
	}
	if file, ok := stdin.(*os.File); ok {
		stat, err := file.Stat()
		if err != nil {
			return false
		}
		return (stat.Mode() & os.ModeCharDevice) == 0
	}
	// TTY metadata describes only the original stream. A caller can supply a
	// different reader, including a value that cannot be compared with ==.
	return deps.IO == nil || !deps.IO.IsStdinTTY() ||
		!reflect.ValueOf(stdin).Comparable() || stdin != deps.IO.In
}

func resolveCodeInput(stdin io.Reader, codeFlag string, files []string) (string, error) {
	if codeFlag != "" {
		return codeFlag, nil
	}
	if len(files) > 0 {
		if len(files) > 1 {
			return "", fmt.Errorf("only one file is supported; got %d", len(files))
		}
		// Let preflight report MISSING_CODE just as it does for an empty file.
		if files[0] == "" {
			return "", nil
		}
		data, err := os.ReadFile(files[0])
		if err != nil {
			return "", fmt.Errorf("failed to read file %s: %w", files[0], err)
		}
		return string(data), nil
	}
	if stdin != nil {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return "", output.WithContext(fmt.Errorf("failed to read from stdin: %w", err), map[string]any{"Stage": "request_input", "Field": "code", "Path": "stdin"})
		}
		return string(data), nil
	}
	return "", nil
}

func convertResults(sdkResults []toolcode.Result) []map[string]any {
	results := make([]map[string]any, 0, len(sdkResults))
	for _, r := range sdkResults {
		m := make(map[string]any)
		if r.Text != nil {
			m["Text"] = *r.Text
		}
		if r.Html != nil {
			m["Html"] = *r.Html
		}
		if r.Markdown != nil {
			m["Markdown"] = *r.Markdown
		}
		if r.Svg != nil {
			m["Svg"] = *r.Svg
		}
		if r.Png != nil {
			m["Png"] = *r.Png
		}
		if r.Jpeg != nil {
			m["Jpeg"] = *r.Jpeg
		}
		if r.Pdf != nil {
			m["Pdf"] = *r.Pdf
		}
		if r.Latex != nil {
			m["Latex"] = *r.Latex
		}
		if r.Json != nil {
			m["Json"] = r.Json
		}
		if r.Javascript != nil {
			m["Javascript"] = *r.Javascript
		}
		if r.Data != nil {
			m["Data"] = r.Data
		}
		if r.Chart != nil {
			m["Chart"] = r.Chart
		}
		m["IsMainResult"] = r.IsMainResult
		if r.Extra != nil {
			m["Extra"] = r.Extra
		}
		if len(m) > 1 {
			results = append(results, m)
		}
	}
	return results
}
