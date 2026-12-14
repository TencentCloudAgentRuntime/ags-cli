package apicli

import "strings"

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

// Tags preserves the first-equals split used by handwritten tag flags.
func Tags(tags []string) []map[string]string {
	var result []map[string]string
	for _, tag := range tags {
		if name, value, ok := strings.Cut(tag, "="); ok {
			result = append(result, map[string]string{"Key": name, "Value": value})
		}
	}
	return result
}

// Filters keeps each repeated name=value flag as a separate filter.
func Filters(filters []string) []map[string]any {
	var result []map[string]any
	for _, filter := range filters {
		if name, value, ok := strings.Cut(filter, "="); ok {
			result = append(result, map[string]any{"Name": name, "Values": []string{value}})
		}
	}
	return result
}
