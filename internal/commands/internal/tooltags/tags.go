package tooltags

import (
	"sort"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
)

const internalTagPrefix = "qcs"

// Values maps complete key/value pairs, keeping the last value for duplicate keys.
func Values(tags []apivalue.Object) map[string]string {
	values := make(map[string]string, len(tags))
	for _, tag := range tags {
		key, hasKey := tag["Key"].(string)
		value, hasValue := tag["Value"].(string)
		if hasKey && hasValue {
			values[key] = value
		}
	}
	return values
}

// Sorted formats tags in key order for text views.
func Sorted(tags []apivalue.Object) []string {
	values := Values(tags)
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for i, key := range keys {
		keys[i] = key + "=" + values[key]
	}
	return keys
}

// FilterInheritedTags keeps complete tag objects while dropping platform tags.
func FilterInheritedTags(tags []apivalue.Object) []map[string]any {
	var result []map[string]any
	for _, tag := range tags {
		if !strings.HasPrefix(tag.String("Key"), internalTagPrefix) {
			result = append(result, map[string]any(tag))
		}
	}
	return result
}
