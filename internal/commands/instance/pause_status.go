package instance

import (
	"fmt"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
)

func pauseResultText(data any, instanceID string) string {
	response, _ := data.(apivalue.Object)
	status := response.String("InstanceStatus")
	switch status {
	case "":
		return fmt.Sprintf("Pause requested: %s", instanceID)
	case "PAUSED":
		return fmt.Sprintf("Instance paused: %s", instanceID)
	default:
		return fmt.Sprintf("Instance pause status: %s (%s)", status, instanceID)
	}
}
