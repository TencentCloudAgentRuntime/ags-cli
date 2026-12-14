package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func checkMCPGlobalFlag(name string) error {
	var hint string
	switch name {
	case "jq":
		hint = "Use the top-level 'jq' input field of agr_run."
	case "help", "h", "generate-skeleton":
		hint = "Use the agr_schema tool."
	case "version", "v":
		hint = "Run the version command with agr_run."
	case "output", "o", "non-interactive", "no-color":
		hint = "agr_run always runs non-interactively with JSON output."
	case "config", "region", "domain", "cloud-endpoint", "secret-id", "secret-key", "token", "debug", "debug-log":
		hint = "Configure server-level flags when launching agr, e.g. agr --region <region> mcp."
	default:
		return nil
	}
	return output.NewUsageError("INVALID_USAGE", "global flag --"+name+" is unavailable in agr_run", hint)
}

func mcpArgv(s CommandSchema, leaf *cobra.Command, in mcpRunInput, readOnly bool) ([]string, error) {
	flags := make(map[string]any, len(in.Flags)+1)
	for _, key := range slices.Sorted(maps.Keys(in.Flags)) {
		name := strings.TrimPrefix(key, "--")
		if err := checkMCPGlobalFlag(name); err != nil {
			return nil, err
		}
		if in.Flags[key] == nil {
			continue
		}
		if _, dup := flags[name]; dup {
			return nil, output.NewUsageError("INVALID_USAGE", "duplicate flag --"+name, "Specify each flag once.")
		}
		flags[name] = in.Flags[key]
	}
	if in.Request != nil {
		if !s.SupportsRequest {
			return nil, output.NewUsageError("INVALID_USAGE", s.Name+" does not support request", "Use agr_schema to inspect supported flags.")
		}
		if _, dup := flags["request"]; dup {
			return nil, output.NewUsageError("INVALID_USAGE", "request conflicts with flags.request", "Use only one request input.")
		}
		flags["request"] = in.Request
	}
	var argv []string
	for _, name := range slices.Sorted(maps.Keys(flags)) {
		f := leaf.Flags().Lookup(name)
		i := slices.IndexFunc(s.Flags, func(f FlagSchema) bool { return f.Name == name })
		if f == nil || f.Hidden || i < 0 {
			return nil, output.NewUsageError("INVALID_USAGE", "unknown flag: "+name, "Use long flag names from agr_schema.")
		}
		flag := s.Flags[i]
		typ := f.Value.Type()
		values := []any{flags[name]}
		if items, ok := flags[name].([]any); ok && (typ == "stringArray" || typ == "stringSlice") {
			values = items
		}
		for _, value := range values {
			if value == nil {
				return nil, output.NewUsageError("INVALID_USAGE", fmt.Sprintf("invalid --%s: array elements cannot be null", name), "Use agr_schema to check flag types.")
			}
			text, err := mcpFlagValue(typ, value)
			if err != nil {
				return nil, output.NewUsageError("INVALID_USAGE", fmt.Sprintf("invalid --%s: %v", name, err), "Use agr_schema to check flag types.")
			}
			if readOnly {
				if (name == "request" || flag.Format == "json" || flag.Type == "json") && strings.HasPrefix(text, "@") {
					return nil, mcpReadOnlyError("@file input for --" + name)
				}
				// Listing is read-only unless prune removes stale tunnel processes.
				if s.Name == "instance.mobile.list" && name == "prune" {
					if prune, _ := strconv.ParseBool(text); prune {
						return nil, mcpReadOnlyError("--prune")
					}
				}
			}
			argv = append(argv, "--"+name+"="+text)
		}
	}
	for _, arg := range in.Args {
		if arg == "--" {
			break
		}
		if arg != "-" && strings.HasPrefix(arg, "-") {
			return nil, output.NewUsageError("INVALID_USAGE", "unexpected flag in positional args", "Use flags for named options and -- before remote arguments.")
		}
	}
	return append(argv, in.Args...), nil
}

func mcpFlagValue(typ string, value any) (string, error) {
	switch v := value.(type) {
	case string:
		return v, nil
	case bool:
		return strconv.FormatBool(v), nil
	case float64:
		if (typ == "int" || typ == "int64" || typ == "uint") && math.Trunc(v) != v {
			return "", fmt.Errorf("expected an integer")
		}
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case map[string]any, []any:
		if typ == "string" {
			data, err := json.Marshal(v)
			return string(data), err
		}
	}
	return "", fmt.Errorf("expected %s", typ)
}
