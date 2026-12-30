package apicli

import (
	"fmt"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// SplitIDs ignores empty items while preserving the spelling of each ID.
func SplitIDs(raw string) []string {
	var ids []string
	for id := range strings.SplitSeq(raw, ",") {
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// OptionalStringList preserves explicit string lists while turning a single
// empty CLI item (--flag "" or --flag=) into an explicit empty slice [].
func OptionalStringList(values []string) []string {
	if len(values) == 1 && values[0] == "" {
		return []string{}
	}
	return values
}

// TagFlag describes the repeatable --tags input parsed by ParseTagFlag.
func TagFlag(usage string) command.FlagSpec {
	return command.FlagSpec{Name: "tags", Usage: usage, Type: command.FlagStringArray}
}

// TagFailureCodes lists the usage failures returned by the tag parsers.
func TagFailureCodes() []string { return []string{"DUPLICATE_TAG", "INVALID_TAG"} }

// ParseTagFlag reports whether --tags was explicitly supplied.
func ParseTagFlag(req command.Request) ([]map[string]any, bool, error) {
	flag := req.Flags["tags"]
	if !flag.Changed {
		return nil, false, nil
	}
	tags, err := ParseTags("tags", flag.Strings)
	return tags, true, err
}

// ParseTags parses an explicit tag list. Keys are unique after trimming.
func ParseTags(flag string, values []string) ([]map[string]any, error) {
	pairs, err := ParseTagPairs(flag, values)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(pairs))
	seen := make(map[string]bool, len(pairs))
	for _, pair := range pairs {
		if seen[pair.Key] {
			return nil, output.NewError(failure.DuplicateTag, fmt.Sprintf("tag key %q is repeated in --%s", pair.Key, flag), "Pass each tag key once.")
		}
		seen[pair.Key] = true
		out = append(out, map[string]any{"Key": pair.Key, "Value": pair.Value})
	}
	return out, nil
}

// FilterFlag describes the repeatable --filter input parsed by ParseFilterFlag.
func FilterFlag(usage string) command.FlagSpec {
	return command.FlagSpec{Name: "filter", Usage: usage, Type: command.FlagStringArray}
}

// FilterFailureCodes lists the usage failures returned by ParseFilters.
func FilterFailureCodes() []string { return []string{"INVALID_FILTER"} }

// ParseFilterFlag reports whether --filter was explicitly supplied.
func ParseFilterFlag(req command.Request) ([]map[string]any, bool, error) {
	flag := req.Flags["filter"]
	if !flag.Changed {
		return nil, false, nil
	}
	filters, err := ParseFilters("filter", flag.Strings)
	return filters, true, err
}

// ParseFilters keeps repeated names as separate entries in input order.
func ParseFilters(flag string, values []string) ([]map[string]any, error) {
	pairs, err := parseKeyValues(flag, "name", failure.InvalidFilter, fmt.Sprintf("Use --%s name=value or omit the flag.", flag), values)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(pairs))
	for _, pair := range pairs {
		out = append(out, map[string]any{"Name": pair.Key, "Values": []string{pair.Value}})
	}
	return out, nil
}

// KeyValue preserves everything after the first equals sign verbatim.
type KeyValue struct{ Key, Value string }

// ParseTagPairs permits repeated keys for tag filters that group their values.
func ParseTagPairs(flag string, values []string) ([]KeyValue, error) {
	return parseKeyValues(flag, "key", failure.InvalidTag, fmt.Sprintf("Example: --%s env=prod", flag), values)
}

func parseKeyValues(flag, label string, code failure.Code, hint string, values []string) ([]KeyValue, error) {
	if len(values) == 0 {
		return nil, output.NewError(code, fmt.Sprintf("--%s requires %s=value with a non-empty %s", flag, label, label), hint)
	}
	pairs := make([]KeyValue, 0, len(values))
	for _, value := range values {
		key, val, ok := strings.Cut(value, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, output.NewError(code, fmt.Sprintf("--%s %q must be %s=value with a non-empty %s", flag, value, label, label), hint)
		}
		pairs = append(pairs, KeyValue{key, val})
	}
	return pairs, nil
}
