// Package apicli binds Cloud API metadata to executable command definitions.
package apicli

import (
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

type FieldSpec = apimeta.FieldSpec
type InputSpec = apimeta.InputSpec

// BindingFor returns an independent binding so mixed commands can customize
// the generated surface without changing the catalog or another invocation.
func BindingFor(id string) command.APIBinding {
	return BindingIn(apimeta.Get(), id)
}

func BindingIn(catalog *apimeta.Catalog, id string) command.APIBinding {
	binding, ok := catalog.Binding(id)
	if !ok {
		panic("unknown API command: " + id)
	}
	action, _ := catalog.Action(binding.Action)
	path := strings.Split(id, ".")
	return command.APIBinding{
		Spec: command.Spec{
			ID: id, Path: path, Use: binding.Use, Short: binding.Short, Long: binding.Long,
			Examples: binding.Examples, Aliases: binding.Aliases, PreserveFlagOrder: binding.PreserveFlagOrder,
			Args: binding.Args, SupportsJSON: true,
			Output: command.OutputSpec{DataType: action.Response, Description: binding.Output, Effects: binding.Effects},
		},
		Groups: GroupsIn(catalog, path[:len(path)-1]...),
		Action: action.Action, RequestType: action.Request, ResponseType: action.Response,
		Fields:             binding.Fields,
		DisableRequestFlag: len(binding.Fields)+len(binding.Excluded) == 0,
	}
}

// GroupsFor resolves the parent chain shared by API commands and workflows.
func GroupsFor(path ...string) []command.GroupSpec {
	return GroupsIn(apimeta.Get(), path...)
}

func GroupsIn(catalog *apimeta.Catalog, path ...string) []command.GroupSpec {
	groups := make([]command.GroupSpec, len(path))
	for i := range path {
		id := strings.Join(path[:i+1], ".")
		group, ok := catalog.Group(id)
		if !ok {
			panic("unknown API group: " + id)
		}
		groups[i] = group
	}
	return groups
}

// Family binds each mapped command below a shared prefix to its domain handler.
func Family(prefix string, bind func(command.APIBinding) command.Def) []command.Def {
	var defs []command.Def
	for id := range apimeta.Get().CommandIDs() {
		if strings.HasPrefix(id, prefix) {
			defs = append(defs, bind(BindingFor(id)))
		}
	}
	return defs
}
