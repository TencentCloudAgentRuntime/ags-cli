package overlay

import (
	"context"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
)

// Cloud binds temporary-instance lifecycle calls to a single SDK snapshot.
type Cloud struct{ SDK *controlplane.SDK }

func CloudCreate(ctx context.Context, toolName, toolID string) (string, error) {
	return (Cloud{SDK: &controlplane.SDK{}}).Create(ctx, toolName, toolID)
}

func (c Cloud) Create(ctx context.Context, toolName, toolID string) (string, error) {
	request := map[string]any{"ToolName": toolName}
	if toolID != "" {
		request = map[string]any{"ToolId": toolID}
	}
	return c.SDK.StartTemporaryInstance(ctx, request)
}

func CloudDelete(ctx context.Context, instanceID string) error {
	return (Cloud{SDK: &controlplane.SDK{}}).Delete(ctx, instanceID)
}

func (c Cloud) Delete(ctx context.Context, instanceID string) error {
	// Temporary instances do not participate in DeleteInstance cache eviction.
	_, err := c.SDK.Call(ctx, "StopSandboxInstance", map[string]any{"InstanceId": instanceID})
	return err
}
