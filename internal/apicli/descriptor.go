// Package apicli converts generated API descriptors into executable command
// modules. It keeps the Cloud API mapping data separate from Cobra wiring so
// generated commands and hand-written workflows can share the same registry.
package apicli

import (
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// APIDescriptor describes one generated Cloud API backed CLI command.
type APIDescriptor struct {
	Spec   command.Spec
	Groups []command.GroupSpec
	API    APISpec
	// Fields describes request assembly. Each field maps one TencentCloud
	// request member to one or more CLI inputs and a parser.
	Fields []FieldSpec
	// DisableRequestFlag suppresses the generic --request JSON mode for
	// commands that do not accept an API request body.
	DisableRequestFlag bool
}

// APISpec records the TencentCloud API action and SDK request/response types.
type APISpec struct {
	Action string
	// RequestType and ResponseType are the SDK type names used for schema output
	// and diagnostics; execution still routes by Action.
	RequestType  string
	ResponseType string
}

type FieldSpec = apimeta.FieldSpec
type InputSpec = apimeta.InputSpec

// DescriptorFor returns an independent binding so mixed commands can customize
// the generated surface without changing the catalog or another invocation.
func DescriptorFor(id string) APIDescriptor {
	catalog := apimeta.Get()
	binding, ok := catalog.Binding(id)
	if !ok {
		panic("unknown API command: " + id)
	}
	action, _ := catalog.Action(binding.Action)
	path := strings.Split(id, ".")
	return APIDescriptor{
		Spec: command.Spec{
			ID: id, Path: path, Use: binding.Use, Short: binding.Short, Long: binding.Long,
			Examples: binding.Examples, Aliases: binding.Aliases, PreserveFlagOrder: binding.PreserveFlagOrder,
			Args: binding.Args, SupportsJSON: true,
			Output: command.OutputSpec{DataType: action.Response, Description: binding.Output, Effects: binding.Effects},
		},
		Groups:             GroupsFor(path[:len(path)-1]...),
		API:                APISpec{Action: action.Action, RequestType: action.Request, ResponseType: action.Response},
		Fields:             binding.Fields,
		DisableRequestFlag: len(binding.Fields)+len(binding.Excluded) == 0,
	}
}

// GroupsFor resolves the parent chain shared by API commands and workflows.
func GroupsFor(path ...string) []command.GroupSpec {
	groups := make([]command.GroupSpec, len(path))
	for i := range path {
		id := strings.Join(path[:i+1], ".")
		group, ok := apimeta.Get().Group(id)
		if !ok {
			panic("unknown API group: " + id)
		}
		groups[i] = group
	}
	return groups
}

// CommandSpec returns the command.Spec with generated flags materialized from
// field inputs, plus the generic --request flag unless disabled.
func (d APIDescriptor) CommandSpec() command.Spec {
	spec := d.Spec
	flags := append([]command.FlagSpec(nil), spec.Flags...)
	for _, field := range d.Fields {
		for _, input := range field.Inputs {
			if input.Positional || input.Flag == "" {
				continue
			}
			flags = append(flags, command.FlagSpec{
				Name:      input.Flag,
				Shorthand: input.Shorthand,
				Aliases:   input.Aliases,
				Usage:     input.Usage,
				Format:    input.Format,
				Fields:    append([]string(nil), input.Fields...),
				Examples:  append([]string(nil), input.Examples...),
				Values:    append([]string(nil), input.Values...),
				Type:      input.Type,
				Default:   input.Default,
				Generated: true,
			})
		}
	}
	if !d.DisableRequestFlag && !hasFlag(flags, "request") {
		flags = append(flags, command.FlagSpec{
			Name:      "request",
			Usage:     "Complete request body as JSON, @file, or - for stdin",
			Type:      command.FlagString,
			Generated: true,
		})
	}
	spec.Flags = flags
	return spec
}

func hasFlag(flags []command.FlagSpec, name string) bool {
	for _, flag := range flags {
		if flag.Name == name {
			return true
		}
		for _, alias := range flag.Aliases {
			if alias == name {
				return true
			}
		}
	}
	return false
}
