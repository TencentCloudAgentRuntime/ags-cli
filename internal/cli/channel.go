package cli

import (
	"strconv"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

var previewEnvErr error

// ResolveChannel selects the command tree before Cobra parses any arguments.
// An invalid setting still attaches the stable tree for output selection.
func ResolveChannel(getenv func(string) string) (apimeta.Channel, error) {
	value := getenv("AGR_UNSTABLE_PREVIEW")
	if value == "" {
		return apimeta.Stable, nil
	}
	enabled, err := strconv.ParseBool(value)
	if err != nil {
		return apimeta.Stable, output.NewUsageError("INVALID_CONFIG", "Invalid boolean value for AGR_UNSTABLE_PREVIEW.", "Set AGR_UNSTABLE_PREVIEW=0 or AGR_UNSTABLE_PREVIEW=1.")
	}
	if enabled {
		return apimeta.Preview, nil
	}
	return apimeta.Stable, nil
}

// SetPreviewError defers startup errors until output selection is complete.
func SetPreviewError(err error) { previewEnvErr = err }
