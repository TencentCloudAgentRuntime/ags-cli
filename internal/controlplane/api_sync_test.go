package controlplane

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
)

// Compare complete request bodies, including explicit false, empty arrays,
// empty strings, nested fields and the absence of optional members.
func TestSignedRequestFidelity(t *testing.T) {
	config.SetSecretID("sid")
	config.SetSecretKey("skey")
	for _, tc := range []struct{ name, action, body string }{
		{"describe pre-cache type", "DescribePreCacheImageTask", `{"PreCacheType":"image_volume","Image":"example:latest","ImageDigest":"sha256:test","ImageRegistryType":"personal"}`},
		{"create pre-cache type", "CreatePreCacheImageTask", `{"PreCacheType":"image_volume","Image":"example:latest","ImageRegistryType":"personal"}`},
		{"create with private registry", "CreatePreCacheImageTask", `{"Image":"example:latest","ImageRegistryType":"custom","ImageRegistryConfig":{"CredentialId":"agc-test","NetworkConfig":{"VpcId":"vpc-test","SubnetId":"subnet-test","SecurityGroupId":"sg-test"}}}`},
		{"create volume with idle ttl", "CreatePreCacheImageTask", `{"PreCacheType":"image_volume","Image":"example:latest","ImageRegistryType":"personal","IdleTTL":"30m"}`},
		{"get volume by ID", "DescribePreCacheImageTask", `{"PreCacheType":"image_volume","PreCacheImageId":"pcvol-test"}`},
		{"list volumes", "DescribePreCacheImageList", `{"PreCacheType":"image_volume","Offset":0,"Limit":20,"NeedTotalCount":false}`},
		{"delete volume by ID", "DeletePreCacheImage", `{"PreCacheType":"image_volume","PreCacheImageId":"pcvol-test"}`},
		{"delete volume by triple", "DeletePreCacheImage", `{"PreCacheType":"image_volume","Image":"example:latest","ImageDigest":"sha256:test","ImageRegistryType":"personal"}`},
		{"delete ordinary image", "DeletePreCacheImage", `{"PreCacheImageId":"pcimg-test"}`},
		{"start mode", "StartSandboxInstance", `{"ToolId":"sdt-test","StartMode":"WAIT_UNTIL_HEALTHY","CustomConfiguration":{"Resources":{"GPUResourceGroupId":"gpug-test"}}}`},
		{"create GPU tool", "CreateSandboxTool", `{"ToolName":"gpu-test","ToolType":"custom","NetworkConfiguration":{"NetworkMode":"SANDBOX"},"CustomConfiguration":{"Resources":{"GPUResourceGroupId":"gpug-test"}}}`},
		{"update GPU tool", "UpdateSandboxTool", `{"ToolId":"sdt-test","CustomConfiguration":{"Resources":{"GPUResourceGroupId":"gpug-test"}}}`},
		{"start instance directory", "StartSandboxInstance", `{"ToolId":"sdt-test","StorageMounts":[{"Name":"runtime","MountPath":"/mnt/runtime","ReadOnly":false,"StorageSource":{"Image":{"Reference":"repo/image:v1","ImageRegistryType":"personal","SubPath":"usr/bin"}}}]}`},
		{"start instance image root", "StartSandboxInstance", `{"ToolId":"sdt-test","StorageMounts":[{"Name":"runtime","MountPath":"/mnt/runtime","ReadOnly":false,"StorageSource":{"Image":{"Reference":"repo/image:v1","ImageRegistryType":"personal","SubPath":""}}}]}`},
		{"update tool omitted subpath", "UpdateSandboxTool", `{"ToolId":"sdt-test","StorageMounts":[{"Name":"runtime","ReadOnly":false,"StorageSource":{"Image":{"Reference":"repo/image:v1","ImageRegistryType":"personal"}}}]}`},
		{"update tool explicit empty subpath", "UpdateSandboxTool", `{"ToolId":"sdt-test","StorageMounts":[{"Name":"runtime","ReadOnly":false,"StorageSource":{"Image":{"Reference":"repo/image:v1","ImageRegistryType":"personal","SubPath":""}}}]}`},

		{"list instances", "DescribeSandboxInstanceList", `{"MaxResults":25,"NextToken":"current-page","NeedTotalCount":true}`},
		{"ordered lookup", "DescribeSandboxInstances", `{"InstanceIds":["ins-b","ins-a","ins-b"]}`},
		{"pre-cache id", "DescribePreCacheImageTask", `{"PreCacheImageId":"cache-test"}`},
		{"snapshot", "CreateSandboxSnapshot", `{"InstanceId":"ins-source","Memory":false,"ClientToken":"snapshot-retry"}`},
		{"list snapshots", "DescribeSandboxSnapshotList", `{"SnapshotIds":["snapshot-test"],"MaxResults":25,"NextToken":"current-page"}`},
		{"delete snapshot", "DeleteSandboxSnapshot", `{"SnapshotId":"snapshot-test"}`},
		{"pause", "PauseSandboxInstance", `{"InstanceId":"ins-unit","Memory":true}`},
		{"resume", "ResumeSandboxInstance", `{"InstanceId":"ins-unit","Timeout":"10m"}`},
		{"clear tags", "ModifyDeployment", `{"DeploymentId":"dpl-a1b2c3d4","Tags":[]}`},
		{"security context", "CreateSandboxTool", `{"CustomConfiguration":{"SecurityContext":{"Privileged":false,"Capabilities":{"Add":["NET_BIND_SERVICE"],"Drop":["ALL"]}}}}`},
		{"computer configurations", "UpdateSandboxTool", `{"ComputerConfiguration":{"WAAConfiguration":{"ImageId":"img-unit"},"OSWorldConfiguration":{"Version":"osworld2"}}}`},
		{"update log configuration", "UpdateSandboxTool", `{"ToolId":"sdt-test","LogConfiguration":{"CLSConfig":{"TopicId":"topic"},"LogSources":{"Files":["/logs/app.log"]}}}`},
		{"liveness probe create tool", "CreateSandboxTool", `{"ToolName":"probe-tool","ToolType":"custom","NetworkConfiguration":{"NetworkMode":"SANDBOX"},"CustomConfiguration":{"LivenessProbe":{"HttpGet":{"Path":"/health","Port":8080}},"RestartPolicy":"Always"}}`},
		{"liveness probe update tool", "UpdateSandboxTool", `{"ToolId":"sdt-test","CustomConfiguration":{"RestartPolicy":"Never","RestartConfig":{"MaxRestarts":0}}}`},
		{"liveness probe start instance", "StartSandboxInstance", `{"ToolId":"sdt-test","CustomConfiguration":{"LivenessProbe":{"HttpGet":{"Path":"/ready","Port":9090,"Scheme":"HTTP"}},"RestartPolicy":"Always","RestartConfig":{"MaxRestarts":0}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want map[string]any
			if err := json.Unmarshal([]byte(tc.body), &want); err != nil {
				t.Fatal(err)
			}
			sdk := &SDK{RawSender: func(_ context.Context, action, _ string, raw []byte) ([]byte, error) {
				var got map[string]any
				if err := json.Unmarshal(raw, &got); err != nil || action != tc.action || !reflect.DeepEqual(got, want) {
					t.Fatalf("sent %s %s, want %s %s", action, raw, tc.action, tc.body)
				}
				return []byte(`{"Response":{"Instance":{"InstanceId":"ins-unit","AuthMode":"NONE"}}}`), nil
			}}
			if _, err := sdk.Call(t.Context(), tc.action, want); err != nil {
				t.Fatal(err)
			}
		})
	}
}
