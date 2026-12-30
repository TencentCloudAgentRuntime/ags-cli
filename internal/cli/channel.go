package cli

import (
	"strconv"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

var previewEnvErr error

// channelIndependent identifies recovery commands available on the stable
// tree even when the startup channel cannot be selected.
func channelIndependent(commandID string) bool {
	return commandID == "explain" || commandID == "init" || strings.HasPrefix(commandID, "config.")
}

// ResolveChannel selects the command tree before Cobra parses any arguments.
// An invalid setting still attaches the stable tree for output selection.
func ResolveChannel(getenv func(string) string) (apimeta.Channel, error) {
	value := getenv("AGR_UNSTABLE_PREVIEW")
	if value == "" {
		return apimeta.Stable, nil
	}
	enabled, err := strconv.ParseBool(value)
	if err != nil {
		return apimeta.Stable, preflight(output.NewError(failure.InvalidConfig, "Invalid boolean value for AGR_UNSTABLE_PREVIEW.", "Set AGR_UNSTABLE_PREVIEW=0 or AGR_UNSTABLE_PREVIEW=1."))
	}
	if enabled {
		return apimeta.Preview, nil
	}
	return apimeta.Stable, nil
}

// SetPreviewError defers startup errors until output selection is complete.
func SetPreviewError(err error) { previewEnvErr = err }
