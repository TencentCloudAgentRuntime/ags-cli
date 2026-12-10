//go:build preview

package list

import (
	"encoding/json"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func validatePaginationRequest(request map[string]any) error {
	offset, limit := request["Offset"], request["Limit"]
	hasOffset, hasLimit := offset != nil, limit != nil
	hasMaxResults := request["MaxResults"] != nil
	nextToken := request["NextToken"]
	hasNextToken := nextToken != nil
	if token, ok := nextToken.(string); ok && token == "" {
		hasNextToken = false
	}
	if (hasOffset || hasLimit) && (hasMaxResults || hasNextToken) {
		return output.NewUsageError("INVALID_PAGINATION", "offset pagination cannot be combined with cursor pagination", "Choose either --offset/--limit or --max-results/--next-token.")
	}
	if hasOffset {
		if n, ok := paginationInteger(offset); !ok || n < 0 {
			return output.NewUsageError("INVALID_PAGINATION", "--offset/Offset must be a non-negative integer", "Use --offset 0 for the first page.")
		}
	}
	if hasLimit {
		if n, ok := paginationInteger(limit); !ok || n < 1 || n > 100 {
			return output.NewUsageError("INVALID_PAGINATION", "--limit/Limit must be an integer between 1 and 100", "Use --limit 20 or omit it for the service default.")
		}
	}
	return nil
}

func paginationInteger(value any) (int64, bool) {
	switch value := value.(type) {
	case int:
		return int64(value), true
	case int64:
		return value, true
	case json.Number:
		n, err := value.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}
