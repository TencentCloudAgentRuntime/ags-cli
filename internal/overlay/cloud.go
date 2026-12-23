package overlay

import (
	"context"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
)

// Cloud binds temporary-instance lifecycle calls to a single SDK snapshot.
// The zero value uses the CLI's process configuration.
type Cloud struct{ SDK *controlplane.SDK }

func (c Cloud) sdk() *controlplane.SDK {
	if c.SDK == nil {
		return &controlplane.SDK{}
	}
	return c.SDK
}

func CloudCreate(ctx context.Context, toolName, toolID string) (string, error) {
	return Cloud{}.Create(ctx, toolName, toolID)
}

func (c Cloud) Create(ctx context.Context, toolName, toolID string) (string, error) {
	request := map[string]any{"ToolName": toolName}
	if toolID != "" {
		request = map[string]any{"ToolId": toolID}
	}
	return c.sdk().StartTemporaryInstance(ctx, request)
}

func CloudDelete(ctx context.Context, instanceID string) error {
	return Cloud{}.Delete(ctx, instanceID)
}

func (c Cloud) Delete(ctx context.Context, instanceID string) error {
	// Temporary instances do not participate in DeleteInstance cache eviction.
	_, err := c.sdk().Call(ctx, "StopSandboxInstance", map[string]any{"InstanceId": instanceID})
	return err
}
