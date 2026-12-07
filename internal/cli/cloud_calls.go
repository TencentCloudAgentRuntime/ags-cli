package cli

import (
	"context"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	ags "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ags/v20250920"
)

var cloudStartSandboxInstance = func(ctx context.Context, sdk *ags.Client, req *ags.StartSandboxInstanceRequest) (*ags.StartSandboxInstanceResponseParams, error) {
	resp, err := client.CallCloud(ctx, "StartSandboxInstance", req, sdk.StartSandboxInstanceWithContext)
	if err != nil {
		return nil, err
	}
	return resp.Response, nil
}

var cloudDescribeSandboxInstanceList = func(ctx context.Context, sdk *ags.Client, req *ags.DescribeSandboxInstanceListRequest) (*ags.DescribeSandboxInstanceListResponseParams, error) {
	resp, err := client.CallCloud(ctx, "DescribeSandboxInstanceList", req, sdk.DescribeSandboxInstanceListWithContext)
	if err != nil {
		return nil, err
	}
	return resp.Response, nil
}

var cloudStopSandboxInstance = func(ctx context.Context, sdk *ags.Client, req *ags.StopSandboxInstanceRequest) (*ags.StopSandboxInstanceResponseParams, error) {
	resp, err := client.CallCloud(ctx, "StopSandboxInstance", req, sdk.StopSandboxInstanceWithContext)
	if err != nil {
		return nil, err
	}
	return resp.Response, nil
}

var cloudAcquireSandboxInstanceToken = func(ctx context.Context, sdk *ags.Client, req *ags.AcquireSandboxInstanceTokenRequest) (*ags.AcquireSandboxInstanceTokenResponseParams, error) {
	resp, err := client.CallCloud(ctx, "AcquireSandboxInstanceToken", req, sdk.AcquireSandboxInstanceTokenWithContext)
	if err != nil {
		return nil, err
	}
	return resp.Response, nil
}
