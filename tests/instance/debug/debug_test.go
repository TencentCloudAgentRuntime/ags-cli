package debug_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestInstanceDebugCommand(t *testing.T) {
	testutil.RunSpecs(t, "AGR instance debug command live smoke")
}

var _ = BeforeSuite(testutil.SetupSuite)
var _ = AfterSuite(testutil.CleanupSuite)

var _ = Describe("instance debug", Ordered, func() {
	var cli *testutil.CLI
	var sourceName string
	var sourceToolID string

	track := func(resource, id string) {
		if !cli.Config.KeepResources && id != "" {
			DeferCleanup(func() {
				cli.Run(context.Background(), "--output", "json", resource, "delete", id, "--yes", "--wait").ExpectSuccess()
			})
		}
	}

	BeforeAll(func() {
		cli = testutil.NewCLI()
		DeferCleanup(cli.Cleanup)
		cli.InitConfig()
		roleArn := os.Getenv("AGR_TEST_ROLE_ARN")
		if roleArn == "" {
			Skip("AGR_TEST_ROLE_ARN is required for image-mount debug tool live smoke")
		}
		sourceName = fmt.Sprintf("agr-debug-%d", time.Now().UnixNano())
		result := cli.Run(context.Background(), "--output", "json", "tool", "create",
			"--tool-name", sourceName,
			"--tool-type", "custom",
			"--description", "AGR live debug source",
			"--default-timeout", "5m",
			"--role-arn", roleArn,
			"--network-configuration", `{"NetworkMode":"PUBLIC"}`,
			"--custom-configuration", `{"Image":"ccr.ccs.tencentyun.com/ags-image/envd:v0.6.13","ImageRegistryType":"personal","Command":["/bin/bash","-c"],"Args":["/usr/bin/envd"],"Resources":{"CPU":"2","Memory":"4Gi"},"Probe":{"HttpGet":{"Path":"/health","Port":49983,"Scheme":"HTTP"},"ReadyTimeoutMs":30000,"ProbeTimeoutMs":1000,"ProbePeriodMs":1000,"SuccessThreshold":1,"FailureThreshold":3},"Ports":[{"Name":"envd","Port":49983,"Protocol":"TCP"}]}`,
		)
		result.ExpectSuccess()
		sourceToolID = testutil.StringField(result.Envelope().Data, "ToolId")
		track("tool", sourceToolID)
	})

	It("creates a debug tool from an existing tool", func() {
		result := cli.Run(context.Background(), "--output", "json", "instance", "debug", "--tool-id", sourceToolID)
		result.ExpectSuccess()

		env := result.Envelope()
		debugToolID := testutil.StringField(env.Data, "ToolId")
		track("tool", debugToolID)
		instanceID := testutil.StringField(env.Data, "InstanceId")
		track("instance", instanceID)
		Expect(debugToolID).NotTo(BeEmpty())
		Expect(instanceID).NotTo(BeEmpty())
		Expect(env.Command).To(Equal("instance.debug"))
		Expect(testutil.StringField(env.Data, "SourceToolId")).To(Equal(sourceToolID))
		Expect(env.Data["ToolName"]).To(MatchRegexp("^" + sourceName + "-debug-[0-9]{14}$"))
		Expect(stringArray(env.Data["SourceCommand"])).To(Equal([]string{"/bin/bash", "-c"}))
		Expect(stringArray(env.Data["SourceArgs"])).To(Equal([]string{"/usr/bin/envd"}))
		probe, ok := env.Data["SourceProbe"].(map[string]any)
		Expect(ok).To(BeTrue())
		Expect(testutil.NumberField(probe, "FailureThreshold")).To(Equal(3))
		Expect(probe).To(HaveKeyWithValue("HttpGet", HaveKeyWithValue("Path", "/health")))
		Expect(env.Data["Connection"]).To(HaveKeyWithValue("Exec", "agr instance exec "+instanceID+" -- '/bin/bash' '-c' '/usr/bin/envd'"))
		Expect(stringArray(env.Data["CleanupCommands"])).To(Equal([]string{
			"agr instance delete " + instanceID + " --yes --wait",
			"agr tool delete " + debugToolID + " --yes --wait",
		}))

		getResult := cli.Run(context.Background(), "--output", "json", "tool", "get", debugToolID)
		getResult.ExpectSuccess()
		tool := getResult.Envelope().Data
		custom, ok := tool["CustomConfiguration"].(map[string]any)
		Expect(ok).To(BeTrue(), "CustomConfiguration should be an object: %#v", tool["CustomConfiguration"])
		Expect(stringArray(custom["Command"])).To(Equal([]string{"/envd"}))
		Expect(stringArray(custom["Args"])).To(BeEmpty())
		Expect(hasEnvdMount(tool["StorageMounts"])).To(BeTrue())
	})
})

func hasEnvdMount(value any) bool {
	mounts, ok := value.([]any)
	if !ok {
		return false
	}
	for _, item := range mounts {
		mount, ok := item.(map[string]any)
		if !ok {
			continue
		}
		storageSource, ok := mount["StorageSource"].(map[string]any)
		if !ok {
			continue
		}
		image, ok := storageSource["Image"].(map[string]any)
		if !ok {
			continue
		}
		if mount["Name"] == "envd" && mount["MountPath"] == "/envd" && mount["ReadOnly"] == true &&
			image["Reference"] == "ccr.ccs.tencentyun.com/ags-image/envd:0.5.14-oci@sha256:43c08fd82898943f93f551d9ccb0cd1792d45d5ae4e315f9146e69efe216f27d" &&
			image["ImageRegistryType"] == "personal" &&
			image["SubPath"] == "/usr/bin/envd" {
			return true
		}
	}
	return false
}

func stringArray(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
