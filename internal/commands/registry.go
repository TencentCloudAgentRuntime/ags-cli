package commands

import (
	"cmp"
	"slices"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	apicall "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/api/call"
	apikeycreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/apikey/create"
	apikeydelete "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/apikey/delete"
	apikeylist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/apikey/list"
	credentialoauth2acquire "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/oauth2/acquire"
	credentialoauth2complete "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/oauth2/complete"
	credentialprovidercreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/provider/create"
	credentialproviderdelete "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/provider/delete"
	credentialproviderget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/provider/get"
	credentialproviderlist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/provider/list"
	credentialproviderupdate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/provider/update"
	credentialsecretdelete "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/secret/delete"
	credentialsecretget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/secret/get"
	credentialsecretlist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/secret/list"
	credentialsecretset "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/secret/set"
	deploymentcreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/deployment/create"
	deploymentdelete "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/deployment/delete"
	deploymentget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/deployment/get"
	deploymentlist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/deployment/list"
	deploymentproxy "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/deployment/proxy"
	deploymentupdate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/deployment/update"
	eventlist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/event/list"
	gpugrouplist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/gpu/group/list"
	gpuresourcelist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/gpu/resource/list"
	gpuspeclist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/gpu/spec/list"
	identitycreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/identity/create"
	identitydelete "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/identity/delete"
	identityget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/identity/get"
	identitylist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/identity/list"
	identitytokencreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/identity/token/create"
	identityupdate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/identity/update"
	instancebrowservnc "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/browser/vnc"
	instancecoderun "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/code/run"
	instancecreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/create"
	instancedebug "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/debug"
	instancedelete "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/delete"
	instanceexec "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/exec"
	instancefiledownload "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/file/download"
	instancefileupload "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/file/upload"
	instanceget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/get"
	instancelist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/list"
	instancelogin "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/login"
	instancelookup "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/lookup"
	instancemobileadb "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/mobile/adb"
	instancemobileconnect "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/mobile/connect"
	instancemobiledisconnect "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/mobile/disconnect"
	instancemobilelist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/mobile/list"
	instancemobiletunnel "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/mobile/tunnel"
	instancepause "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/pause"
	instanceproxy "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/proxy"
	instanceresume "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/resume"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/snapshot"
	instanceupdate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/update"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/precacheimagecleanuppolicy"
	precacheimagetaskcreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/precacheimagetask/create"
	precacheimagetaskget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/precacheimagetask/get"
	precacheimagetasklist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/precacheimagetask/list"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/session"
	toolcreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/tool/create"
	tooldelete "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/tool/delete"
	toolfork "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/tool/fork"
	toolget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/tool/get"
	toollist "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/tool/list"
	toolupdate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/tool/update"
)

func handwritten() []command.Def {
	return []command.Def{
		apicall.Module(),
		apikeycreate.Module(),
		apikeydelete.Module(),
		apikeylist.Module(),
		credentialoauth2acquire.Module(),
		credentialoauth2complete.Module(),
		credentialprovidercreate.Module(),
		credentialproviderdelete.Module(),
		credentialproviderget.Module(),
		credentialproviderlist.Module(),
		credentialproviderupdate.Module(),
		credentialsecretdelete.Module(),
		credentialsecretget.Module(),
		credentialsecretlist.Module(),
		credentialsecretset.Module(),
		deploymentcreate.Module(),
		deploymentdelete.Module(),
		deploymentget.Module(),
		deploymentlist.Module(),
		deploymentproxy.Module(),
		deploymentupdate.Module(),
		eventlist.Module(),
		gpugrouplist.Module(),
		gpuresourcelist.Module(),
		gpuspeclist.Module(),
		identitycreate.Module(),
		identitydelete.Module(),
		identityget.Module(),
		identitylist.Module(),
		identitytokencreate.Module(),
		identityupdate.Module(),
		instancebrowservnc.Module(),
		instancecoderun.Module(),
		instancecreate.Module(),
		instancedebug.Module(),
		instancedelete.Module(),
		instanceexec.Module(),
		instancefiledownload.Module(),
		instancefileupload.Module(),
		instanceget.Module(),
		instancelist.Module(),
		instancelogin.Module(),
		instancelookup.Module(),
		instancemobileadb.Module(),
		instancemobileconnect.Module(),
		instancemobiledisconnect.Module(),
		instancemobilelist.Module(),
		instancemobiletunnel.Module(),
		instancepause.Module(),
		instanceproxy.Module(),
		instanceresume.Module(),
		instanceupdate.Module(),
		precacheimagetaskcreate.Module(),
		precacheimagetaskget.Module(),
		precacheimagetasklist.Module(),
		toolcreate.Module(),
		tooldelete.Module(),
		toolfork.Module(),
		toolget.Module(),
		toollist.Module(),
		toolupdate.Module(),
	}
}

// Registry combines channel-specific workflows and mixed commands with every
// remaining mapped command. Registration order is independent of build tags.
func Registry() (*command.Registry, error) {
	defs := append(handwritten(), previewCommands()...)
	overrides := make(map[string]bool, len(defs))
	for _, def := range defs {
		overrides[def.Spec.ID] = true
	}
	for id := range apimeta.Get().CommandIDs() {
		if !overrides[id] {
			defs = append(defs, apiCommand(id))
		}
	}
	slices.SortFunc(defs, func(a, b command.Def) int { return cmp.Compare(a.Spec.ID, b.Spec.ID) })
	registry := command.NewRegistry()
	for _, def := range defs {
		if err := registry.Register(def); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

// These families share validation or presentation across all their API leaves.
func apiCommand(id string) command.Def {
	api := apicli.DescriptorFor(id)
	switch {
	case strings.HasPrefix(id, "session."):
		return session.NewModule(api)
	case strings.HasPrefix(id, "instance.snapshot."):
		return snapshot.NewModule(api)
	case strings.HasPrefix(id, "pre-cache-image-cleanup-policy."):
		return precacheimagecleanuppolicy.NewModule(api)
	default:
		return apicli.NewModule(api)
	}
}
