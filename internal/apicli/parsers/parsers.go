// Package parsers contains the small parser registry used by generated API
// commands to translate normalized CLI inputs into TencentCloud request values.
package parsers

import (
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	requestio "github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
)

// FieldContext identifies the command and API field currently being parsed.
// Stdin is provided for parsers that accept "-" or other stream-backed inputs.
type FieldContext struct {
	InputSource requestio.InputSource
	Command     string
	Action      string
	Field       string
	Stdin       io.Reader
}

// FieldInputs contains the collected CLI inputs for one API field, keyed by the
// descriptor's input or flag name.
type FieldInputs struct {
	ByFlag map[string]FlagInput
}

// FlagInput is the normalized value captured from a single CLI flag or
// positional argument. Changed distinguishes "not provided" from a zero value.
type FlagInput struct {
	Changed    bool
	Values     []string
	Positional bool
}

// FieldParser converts one field's CLI inputs into an API request value. The
// boolean return value reports whether the field should be included at all.
type FieldParser interface {
	Parse(ctx FieldContext, inputs FieldInputs) (any, bool, error)
}

type parserFunc func(FieldContext, FieldInputs) (any, bool, error)

// Parse adapts a parser function to the FieldParser interface.
func (f parserFunc) Parse(ctx FieldContext, inputs FieldInputs) (any, bool, error) {
	return f(ctx, inputs)
}

// FieldParsers maps stable parser IDs from mapping.yaml to parser implementations.
var FieldParsers = map[string]FieldParser{
	"common.default_string":       parserFunc(defaultString),
	"common.default_bool":         parserFunc(defaultBool),
	"common.default_int":          parserFunc(defaultInt),
	"common.default_string_array": parserFunc(defaultStringArray),
	"common.default_json":         parserFunc(defaultJSON),
}

// Exists reports whether a parser ID is registered.
func Exists(name string) bool {
	_, ok := FieldParsers[name]
	return ok
}

func defaultString(_ FieldContext, inputs FieldInputs) (any, bool, error) {
	for _, in := range inputs.ByFlag {
		if in.Changed && len(in.Values) > 0 {
			return in.Values[len(in.Values)-1], true, nil
		}
	}
	return nil, false, nil
}

func defaultBool(_ FieldContext, inputs FieldInputs) (any, bool, error) {
	for _, in := range inputs.ByFlag {
		if in.Changed {
			if len(in.Values) == 0 {
				return true, true, nil
			}
			return in.Values[len(in.Values)-1] == "true", true, nil
		}
	}
	return nil, false, nil
}

func defaultInt(ctx FieldContext, inputs FieldInputs) (any, bool, error) {
	for flag, in := range inputs.ByFlag {
		if in.Changed && len(in.Values) > 0 {
			raw := in.Values[len(in.Values)-1]
			if in.Positional {
				value, err := ParsePositionalInt(flag, raw)
				if err != nil {
					return nil, false, err
				}
				return value, true, nil
			}
			value, err := strconv.Atoi(raw)
			if err != nil {
				return nil, false, fmt.Errorf("%s.%s --%s: %w", ctx.Command, ctx.Field, flag, err)
			}
			return value, true, nil
		}
	}
	return nil, false, nil
}

// ParsePositionalInt applies the same usage error in flag and raw request modes.
func ParsePositionalInt(name, raw string) (int, error) {
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, output.NewError(failure.InvalidPositionalArg, fmt.Sprintf("%s must be an integer, got %q", name, raw), "").WithCause(err)
	}
	return value, nil
}

func defaultStringArray(_ FieldContext, inputs FieldInputs) (any, bool, error) {
	var values []string
	for _, flag := range slices.Sorted(maps.Keys(inputs.ByFlag)) {
		in := inputs.ByFlag[flag]
		if !in.Changed {
			continue
		}
		if len(in.Values) == 0 || slices.ContainsFunc(in.Values, func(v string) bool { return strings.TrimSpace(v) == "" }) {
			if in.Positional {
				return nil, false, output.NewError(failure.InvalidUsage, fmt.Sprintf("%s cannot contain empty values", flag), fmt.Sprintf("Provide non-empty values for %s.", flag))
			}
			return nil, false, output.NewError(failure.InvalidUsage, fmt.Sprintf("--%s cannot contain empty values", flag), fmt.Sprintf("Provide non-empty values for --%s or omit the flag.", flag))
		}
		if values == nil {
			values = in.Values
		}
	}
	if values == nil {
		return nil, false, nil
	}
	return append([]string(nil), values...), true, nil
}

func defaultJSON(ctx FieldContext, inputs FieldInputs) (any, bool, error) {
	for flag, in := range inputs.ByFlag {
		if !in.Changed || len(in.Values) == 0 {
			continue
		}
		var out any
		if err := parseJSONValue(ctx, flag, in.Values[len(in.Values)-1], &out); err != nil {
			return nil, false, err
		}
		return out, true, nil
	}
	return nil, false, nil
}

func parseJSONValue(ctx FieldContext, flag, value string, target any) error {
	data, err := readJSONFlagValue(ctx, flag, value)
	if err != nil {
		return err
	}
	if err := requestio.DecodeJSON(data, target); err != nil {
		return output.NewError(failure.InvalidJSONFlag,
			fmt.Sprintf("invalid JSON for --%s: %v", flag, err),
			fmt.Sprintf("Provide a valid JSON value for --%s, @file, or - for stdin.", flag),
		).WithCause(output.WithContext(err, map[string]any{"Stage": "request_parse", "Field": flag}))
	}
	return nil
}

func readJSONFlagValue(ctx FieldContext, flag, value string) ([]byte, error) {
	if err := ctx.InputSource.Check(value); err != nil {
		return nil, err
	}
	switch {
	case value == "-":
		if ctx.Stdin == nil {
			return nil, output.NewError(failure.InvalidRequestInput, "stdin is not available for JSON flag value", "Provide inline JSON or @file.")
		}
		data, err := io.ReadAll(ctx.Stdin)
		if err != nil {
			return nil, output.NewError(failure.InvalidRequestInput, fmt.Sprintf("failed to read JSON flag from stdin: %v", err), "Provide valid JSON via stdin, inline JSON, or @file.").WithCause(output.WithContext(err, map[string]any{"Stage": "request_input", "Field": flag, "Path": "stdin"}))
		}
		return data, nil
	case strings.HasPrefix(value, "@"):
		data, err := os.ReadFile(strings.TrimPrefix(value, "@"))
		if err != nil {
			return nil, output.NewError(failure.InvalidRequestInput, fmt.Sprintf("failed to read JSON flag file %s: %v", strings.TrimPrefix(value, "@"), err), "Check that the file exists and is readable.").WithCause(output.WithContext(err, map[string]any{"Stage": "request_input", "Field": flag}))
		}
		return data, nil
	default:
		return []byte(value), nil
	}
}
