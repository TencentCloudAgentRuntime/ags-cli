package overlay

import (
	"context"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
)

func CloudCreate(ctx context.Context, toolName, toolID string) (string, error) {
	request := map[string]any{"ToolName": toolName}
	if toolID != "" {
		request = map[string]any{"ToolId": toolID}
	}
	return (&controlplane.SDK{}).StartTemporaryInstance(ctx, request)
}

func CloudDelete(ctx context.Context, instanceID string) error {
	// Temporary instances do not participate in DeleteInstance cache eviction.
	_, err := (&controlplane.SDK{}).Call(ctx, "StopSandboxInstance", map[string]any{"InstanceId": instanceID})
	return err
}
