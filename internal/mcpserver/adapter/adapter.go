package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/fsguard"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/policy"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
)

func searchBuilder(defs []command.Def) func(command.Deps) (command.Runtime, error) {
	return func(command.Deps) (command.Runtime, error) {
		return command.Runtime{Handler: command.HandlerFunc(func(_ context.Context, req command.Request) (*command.Result, error) {
			query := strings.ToLower(req.Flags["query"].String)
			matches := []map[string]any{}
			for _, def := range defs {
				summary := descriptionFor(def.Spec)
				if strings.Contains(strings.ToLower(def.Spec.ID+" "+summary), query) {
					matches = append(matches, map[string]any{"ID": def.Spec.ID, "Summary": summary, "ReadOnly": policy.ReadOnly(def)})
				}
			}
			return &command.Result{Data: matches}, nil
		})}, nil
	}
}

func invalid(msg string) error {
	return output.NewUsageError("INVALID_USAGE", msg, "Check the tool input schema.")
}

// json.Number has string kind, so the schema validator would accept it as
// a string. Build a validation-only copy so nested request values keep
// their exact spelling until the command validates and marshals them.
func normalizeNumbers(v any) (any, error) {
	switch x := v.(type) {
	case json.Number:
		if n, ok := cmdtree.ExactInt64(x); ok {
			return n, nil
		}
		n, err := x.Float64()
		if err != nil {
			return nil, invalid("expected a finite number")
		}
		return n, nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			n, err := normalizeNumbers(item)
			if err != nil {
				return nil, err
			}
			out[k] = n
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			n, err := normalizeNumbers(item)
			if err != nil {
				return nil, err
			}
			out[i] = n
		}
		return out, nil
	}
	return v, nil
}

// Convert numeric inputs to the command's exact Go types before validation.
func (p Plan) decode(raw json.RawMessage) (map[string]any, error) {
	args := map[string]any{}
	if len(raw) > 0 {
		if err := request.DecodeJSON(raw, &args); err != nil || args == nil {
			return nil, invalid("expected an argument object")
		}
	}
	for key, v := range args {
		n, ok := v.(json.Number)
		prop := p.schema.Schema().Properties[key]
		if !ok || prop == nil {
			continue
		}
		switch prop.Type {
		case "integer":
			i, ok := cmdtree.ExactInt64(n)
			if !ok || int64(int(i)) != i {
				return nil, invalid("expected an in-range integer")
			}
			args[key] = int(i)
		case "number":
			f, err := n.Float64()
			if err != nil {
				return nil, invalid("expected a finite number")
			}
			args[key] = f
		}
	}
	validateArgs, err := normalizeNumbers(args)
	if err != nil {
		return nil, err
	}
	if err := p.schema.Validate(validateArgs); err != nil {
		// Probe the validation-only copy with all empty arrays filled. Only
		// report the first flag's error if no other schema violation remains.
		probe := validateArgs.(map[string]any)
		var first *command.FlagSpec
		for i := range p.Def.Spec.Flags {
			f := &p.Def.Spec.Flags[i]
			if f.EmptyArrayError == nil || f.Hidden {
				continue
			}
			name := snake(f.Name)
			if items, ok := args[name].([]any); ok && len(items) == 0 && p.schema.Schema().Properties[name] != nil {
				probe[name] = []any{"k=v"}
				if first == nil {
					first = f
				}
			}
		}
		if first != nil && p.schema.Validate(probe) == nil {
			return nil, first.EmptyArrayError(first.Name)
		}
		return nil, invalid("arguments do not match the tool schema: " + err.Error())
	}
	return args, nil
}

type sanitizedError struct{ err error }

func (e sanitizedError) Error() string { return e.err.Error() }
func (e sanitizedError) Unwrap() error { return e.err }

// IsSanitizedError distinguishes invocation diagnostics from adapter validation
// errors that still need the request's redaction policy.
func IsSanitizedError(err error) bool {
	var sanitized sanitizedError
	return errors.As(err, &sanitized)
}

func (p Plan) Run(ctx context.Context, raw json.RawMessage, opts invocation.Options, guard *fsguard.Guard) (*output.Envelope, error) {
	args, err := p.decode(raw)
	if err != nil {
		return nil, err
	}
	def := p.Def
	spec := def.Spec
	if policy.Delete(def) && args["confirm"] != true && (p.schema.Schema().Properties["dry_run"] == nil || args["dry_run"] != true) {
		return nil, output.NewUsageError("CONFIRMATION_REQUIRED", "deletion requires confirm: true", "Preview the operation with dry_run if supported.")
	}
	var positional, tail []string
	dash := -1
	if fileTool(spec.ID) {
		def.Build = fileBuilder(spec.ID, args, guard)
		spec.Args = nil
	} else {
		for _, a := range spec.Args {
			value, ok := args[snake(a.Name)]
			if !ok {
				continue
			}
			if a.AfterDash {
				dash = len(positional)
			}
			if n, ok := value.(int); ok {
				value = strconv.Itoa(n)
			}
			values := []any{value}
			if a.Repeatable {
				values = value.([]any)
			}
			for _, v := range values {
				s, ok := v.(string)
				if !ok {
					return nil, invalid("expected string arguments")
				}
				if a.AfterDash {
					tail = append(tail, s)
				} else {
					if strings.TrimSpace(s) == "" {
						return nil, invalid("empty positional argument")
					}
					positional = append(positional, s)
				}
			}
		}
	}
	flags := map[string]any{}
	for _, f := range spec.Flags {
		// Some non-interactive delete handlers still require explicit CLI consent.
		if f.Name == "yes" && args["confirm"] == true {
			flags[f.Name] = true
		} else if v, ok := args[snake(f.Name)]; ok {
			flags[f.Name] = v
		}
	}
	if spec.ID == "instance.code.run" && strings.TrimSpace(flags["code"].(string)) == "" {
		return nil, invalid("provide non-empty inline code")
	}
	req, err := cmdtree.BuildRequestFrom(spec, positional, tail, dash, flags)
	if err != nil {
		return nil, invalid(err.Error())
	}
	opts.InputSource = request.InlineOnly
	opts.PreserveCause = false // MCP must only receive sanitized invocation errors.
	start := time.Now()
	result, err := invocation.Execute(ctx, def, opts, func() (command.Request, error) { return req, nil })
	if err != nil {
		return nil, sanitizedError{err: err}
	}
	if result == nil {
		return nil, invalid("missing command result")
	}
	if failure := result.Failure; failure != nil && len(result.Effects) > 0 {
		switch spec.ID {
		case "instance.create":
			failure.Fix = ""
			if p.HasGet {
				failure.Hint = "The instance was created. Check its status with agr_instance_get using the returned InstanceId before retrying."
			} else {
				failure.Hint = "The instance was created. Check the returned InstanceId via the CLI or console before retrying."
			}
		case "tool.create", "tool.fork":
			failure.Fix = ""
			if p.HasToolGet {
				failure.Hint = "The tool was created. Check its status with agr_tool_get using the returned ToolId before retrying."
			} else {
				failure.Hint = "The tool was created. Check the returned ToolId via the CLI or console before retrying."
			}
		default:
			switch failure.Code {
			case "WAIT_TIMEOUT", "WAIT_FAILED", "WAIT_PREEMPTED":
				if strings.Contains(failure.Hint, "agr ") {
					failure.Fix = ""
					failure.Hint = "The operation was accepted. Inspect Meta.Effects or the resource ID and check the remote state before retrying."
				}
			}
		}
	}
	if result.Failure == nil && result.Cause != nil {
		return nil, sanitizedError{err: result.Cause}
	}
	env := invocation.BuildEnvelope(def, result, time.Since(start).Milliseconds())
	output.FinalizeEnvelope(env)
	return env, nil
}
