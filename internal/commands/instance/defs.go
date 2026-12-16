// Package instance defines the instance commands.
package instance

import (
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
)

// Defs returns the instance commands.
func Defs() []command.Def {
	return append(apicli.Family("instance.snapshot.", snapshotDef),
		browserVNCDef(),
		codeRunDef(),
		createDef(),
		debugDef(),
		deleteDef(),
		execDef(),
		fileDownloadDef(),
		fileUploadDef(),
		getDef(),
		listDef(),
		loginDef(),
		lookupDef(),
		mobileADBDef(),
		mobileConnectDef(),
		mobileDisconnectDef(),
		mobileListDef(),
		mobileTunnelDef(),
		transitionDef(resourcewait.OperationPause),
		proxyDef(),
		transitionDef(resourcewait.OperationResume),
		transitionDef(resourcewait.OperationUpdate),
	)
}

func codeGroups() []command.GroupSpec {
	return append(apicli.GroupsFor("instance"), command.GroupSpec{Path: []string{"instance", "code"}, Use: "code", Short: "Code execution commands"})
}

func fileGroups() []command.GroupSpec {
	return append(apicli.GroupsFor("instance"), command.GroupSpec{
		Path:  []string{"instance", "file"},
		Use:   "file",
		Short: "File operations in sandbox",
		Long: `Upload and download files in a sandbox instance.

Examples:
  agr instance file upload ins-xxxx local.txt /home/user/remote.txt
  agr instance file download ins-xxxx /home/user/remote.txt local.txt
  echo "data" | agr instance file upload ins-xxxx - /home/user/data.txt
  agr instance file download ins-xxxx /home/user/data.txt -`,
	})
}

func mobileGroups() []command.GroupSpec {
	return append(apicli.GroupsFor("instance"), command.GroupSpec{
		Path:  []string{"instance", "mobile"},
		Use:   "mobile",
		Short: "Mobile sandbox ADB commands",
		Long: `Manage ADB connections to mobile sandbox instances.

Examples:
  agr instance mobile connect <instance-id>
  agr instance mobile list
  agr instance mobile adb <instance-id> -- shell ls /sdcard
  agr instance mobile disconnect <instance-id>`,
	})
}

func browserGroups() []command.GroupSpec {
	return append(apicli.GroupsFor("instance"), command.GroupSpec{Path: []string{"instance", "browser"}, Use: "browser", Short: "Browser sandbox commands"})
}
