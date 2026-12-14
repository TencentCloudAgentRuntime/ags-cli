package instance

import (
	"fmt"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
)

func pauseResultText(data any, instanceID string) (string, error) {
	response, _ := data.(apivalue.Object)
	raw := response["InstanceStatus"]
	status, ok := raw.(string)
	if raw != nil && !ok {
		return "", fmt.Errorf("PauseSandboxInstance: InstanceStatus must be a string or null")
	}
	switch status {
	case "":
		return fmt.Sprintf("Pause requested: %s", instanceID), nil
	case "PAUSED":
		return fmt.Sprintf("Instance paused: %s", instanceID), nil
	default:
		return fmt.Sprintf("Instance pause status: %s (%s)", status, instanceID), nil
	}
}
