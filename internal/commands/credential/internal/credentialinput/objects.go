package credentialinput

import (
	"fmt"
	"maps"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli/request"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// ParseObjectArrayFlag parses a JSON array of objects with keyName and Value fields.
func ParseObjectArrayFlag(flagName, raw, keyName string) ([]map[string]string, error) {
	var items []map[string]string
	if err := request.ParseJSONFlagValue(flagName, raw, &items); err != nil {
		return nil, err
	}
	invalid := func(problem string) error {
		return output.NewCLIError(&output.Failure{
			Code:    "INVALID_JSON_FLAG",
			Kind:    output.KindUsage,
			Message: fmt.Sprintf("--%s %s", flagName, problem),
			Hint:    fmt.Sprintf(`Use a JSON array of {"%s":"...","Value":"..."} objects.`, keyName),
			Details: map[string]any{"Stage": "request_parse", "Field": flagName},
		})
	}
	if items == nil {
		return nil, invalid("must be a JSON array")
	}
	for i, item := range items {
		if item == nil {
			return nil, invalid(fmt.Sprintf("item %d must be an object", i+1))
		}
		for key := range maps.Keys(item) {
			if key != keyName && key != "Value" {
				return nil, invalid(fmt.Sprintf("item %d contains an unknown key", i+1))
			}
		}
	}
	return items, nil
}
