package credential

import (
	"fmt"
	"io"
	"maps"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
)

// parseObjectArrayFlag parses a JSON array of objects with keyName and Value fields.
func parseObjectArrayFlag(flagName, raw, keyName string, stdin io.Reader, source request.InputSource) ([]map[string]string, error) {
	var rawItems []map[string]any
	if err := source.ParseJSONFlagValue(flagName, raw, stdin, &rawItems); err != nil {
		return nil, err
	}
	invalid := func(problem string) error {
		return output.NewCLIError(&output.Failure{
			Code:    string(failure.InvalidJSONFlag),
			Kind:    output.KindUsage,
			Message: fmt.Sprintf("--%s %s", flagName, problem),
			Hint:    fmt.Sprintf(`Use a JSON array of {"%s":"...","Value":"..."} objects.`, keyName),
			Details: map[string]any{"Stage": "request_parse", "Field": flagName},
		})
	}
	if rawItems == nil {
		return nil, invalid("must be a JSON array")
	}
	items := make([]map[string]string, 0, len(rawItems))
	for i, item := range rawItems {
		if item == nil {
			return nil, invalid(fmt.Sprintf("item %d must be an object", i+1))
		}
		for key := range maps.Keys(item) {
			if key != keyName && key != "Value" {
				return nil, invalid(fmt.Sprintf("item %d contains an unknown key", i+1))
			}
		}
		keyValue, hasKey := item[keyName]
		value, hasValue := item["Value"]
		if !hasKey || !hasValue {
			return nil, invalid(fmt.Sprintf("item %d must contain both %q and %q", i+1, keyName, "Value"))
		}
		keyString, keyIsString := keyValue.(string)
		valueString, valueIsString := value.(string)
		if !keyIsString || !valueIsString {
			return nil, invalid(fmt.Sprintf("item %d must have string values for %q and %q", i+1, keyName, "Value"))
		}
		items = append(items, map[string]string{keyName: keyString, "Value": valueString})
	}
	return items, nil
}
