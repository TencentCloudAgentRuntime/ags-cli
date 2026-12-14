//go:build preview

package commands

import (
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	harnessacp "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/acp"
	harnesscreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/create"
	harnessdelete "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/delete"
	harnessendpoint "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/endpoint"
	harnessenginelist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/engine/list"
	harnessget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/get"
	harnesslist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/list"
	harnessprompt "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/prompt"
	harnessproxy "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/proxy"
	harnessrevisioncreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/revision/create"
	harnessrevisiondiff "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/revision/diff"
	harnessrevisionget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/revision/get"
	harnessrevisionlist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/revision/list"
	harnessrevisionpublish "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/revision/publish"
	harnessstatus "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/status"
	harnesstoolget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/tool/get"
	harnesstoollist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/tool/list"
	harnessupdate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/update"
	harnessweb "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness/web"
	modelprovidercreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/modelprovider/create"
	modelproviderdelete "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/modelprovider/delete"
	modelproviderget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/modelprovider/get"
	modelproviderlist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/modelprovider/list"
	modelproviderrevisionget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/modelprovider/revision/get"
	modelproviderrevisionlist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/modelprovider/revision/list"
	modelproviderupdate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/modelprovider/update"
)

func previewCommands() []command.Def {
	return []command.Def{
		harnessacp.Module(),
		harnesscreate.Module(),
		harnessdelete.Module(),
		harnessendpoint.Module(),
		harnessenginelist.Module(),
		harnessget.Module(),
		harnesslist.Module(),
		harnessprompt.Module(),
		harnessproxy.Module(),
		harnessrevisioncreate.Module(),
		harnessrevisiondiff.Module(),
		harnessrevisionget.Module(),
		harnessrevisionlist.Module(),
		harnessrevisionpublish.Module(),
		harnessstatus.Module(),
		harnesstoolget.Module(),
		harnesstoollist.Module(),
		harnessupdate.Module(),
		harnessweb.Module(),
		modelprovidercreate.Module(),
		modelproviderdelete.Module(),
		modelproviderget.Module(),
		modelproviderlist.Module(),
		modelproviderrevisionget.Module(),
		modelproviderrevisionlist.Module(),
		modelproviderupdate.Module(),
	}
}
