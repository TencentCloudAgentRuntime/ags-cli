package harnesscli

import (
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// These definitions are also inspected from stable for discovery hints.
func Binding(id string) command.APIBinding {
	return apicli.BindingIn(apimeta.ForChannel(apimeta.Preview), id)
}

func Groups(path ...string) []command.GroupSpec {
	return apicli.GroupsIn(apimeta.ForChannel(apimeta.Preview), path...)
}
