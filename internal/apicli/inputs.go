package apicli

import (
	"fmt"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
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

// TagFlag describes the repeatable --tags input parsed by ParseTags.
func TagFlag(usage string) command.FlagSpec {
	return command.FlagSpec{Name: "tags", Usage: usage, Type: command.FlagStringArray, EmptyArrayError: invalidTag}
}

func invalidTag(flag string) error {
	return output.NewUsageError("INVALID_TAG", fmt.Sprintf("--%s requires key=value with a non-empty key", flag), fmt.Sprintf("Example: --%s env=prod", flag))
}

// TagFailureCodes lists the usage failures returned by the tag parsers.
func TagFailureCodes() []string { return []string{"DUPLICATE_TAG", "INVALID_TAG"} }

// ParseTags parses an explicit tag list. Keys are unique after trimming, and
// everything after the first equals sign belongs to the value.
func ParseTags(flag string, values []string) ([]map[string]any, error) {
	if len(values) == 0 {
		return nil, invalidTag(flag)
	}
	out := make([]map[string]any, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, v := range values {
		key, val, ok := strings.Cut(v, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, invalidTag(flag)
		}
		if seen[key] {
			return nil, output.NewUsageError("DUPLICATE_TAG", fmt.Sprintf("tag key %q is repeated in --%s", key, flag), "Pass each tag key once.")
		}
		seen[key] = true
		out = append(out, map[string]any{"Key": key, "Value": val})
	}
	return out, nil
}

// ParseTagsOrClear preserves the explicit empty list used to clear tags on
// harness and model-provider updates.
func ParseTagsOrClear(flag string, values []string) ([]map[string]any, error) {
	if len(values) == 0 || (len(values) == 1 && strings.TrimSpace(values[0]) == "") {
		return []map[string]any{}, nil
	}
	return ParseTags(flag, values)
}

// FilterFlag describes the repeatable --filter input parsed by ParseFilters.
func FilterFlag(usage string) command.FlagSpec {
	return command.FlagSpec{Name: "filter", Usage: usage, Type: command.FlagStringArray, EmptyArrayError: invalidFilter}
}

func invalidFilter(flag string) error {
	return output.NewUsageError("INVALID_FILTER", fmt.Sprintf("--%s requires name=value with a non-empty name", flag), fmt.Sprintf("Use --%s name=value or omit the flag.", flag))
}

// FilterFailureCodes lists the usage failures returned by ParseFilters.
func FilterFailureCodes() []string { return []string{"INVALID_FILTER"} }

// ParseFilters keeps repeated names as separate entries in input order.
func ParseFilters(flag string, values []string) ([]map[string]any, error) {
	if len(values) == 0 {
		return nil, invalidFilter(flag)
	}
	out := make([]map[string]any, 0, len(values))
	for _, v := range values {
		name, val, ok := strings.Cut(v, "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return nil, invalidFilter(flag)
		}
		out = append(out, map[string]any{"Name": name, "Values": []string{val}})
	}
	return out, nil
}
