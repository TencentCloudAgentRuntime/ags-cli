package commands

import (
	"cmp"
	"slices"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/api"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/apikey"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/deployment"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/event"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/gpu"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/identity"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/modelprovider"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/precache"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/session"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/tool"
)

// Registry collects domain definitions and binds the remaining mapped API commands.
func Registry() (*command.Registry, error) {
	defs := slices.Concat(
		api.Defs(),
		apikey.Defs(),
		credential.Defs(),
		deployment.Defs(),
		event.Defs(),
		gpu.Defs(),
		identity.Defs(),
		instance.Defs(),
		precache.Defs(),
		session.Defs(),
		tool.Defs(),
	)
	if apimeta.ActiveChannel() == apimeta.Preview {
		defs = append(defs, previewCommands()...)
	}
	overrides := make(map[string]bool, len(defs))
	for _, def := range defs {
		overrides[def.Spec.ID] = true
	}
	for id := range apimeta.Get().CommandIDs() {
		if !overrides[id] {
			defs = append(defs, apicli.NewDef(apicli.BindingFor(id)))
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

func previewCommands() []command.Def {
	return slices.Concat(harness.Defs(), modelprovider.Defs())
}
