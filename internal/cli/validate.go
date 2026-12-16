package cli

import (
	"sort"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func isNotFoundCLIError(err error) bool {
	cliErr := ClassifyCLIError(err)
	return cliErr != nil && cliErr.Failure != nil && cliErr.Failure.Kind == output.KindNotFound
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
