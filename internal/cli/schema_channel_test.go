package cli

import (
	"slices"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdschema"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

func TestRequestSchemaRetainsFieldsWithoutFlags(t *testing.T) {
	catalog := apimeta.Get()
	// A fully excluded flag set must not erase the --request contract.
	api := command.APIBinding{RequestType: "StartSandboxInstanceRequest"}
	schema := CommandSchema{Name: "fixture", Flags: []FlagSchema{{Name: "request", Type: "string"}, {Name: "wait", Type: "bool"}}}
	cmdschema.ApplyAPIRequest(&schema, api)
	if slices.ContainsFunc(schema.Flags, func(flag FlagSchema) bool { return flag.Name == "client-token" }) {
		t.Fatal("excluded flag retained in schema")
	}
	if !slices.ContainsFunc(schema.Flags, func(flag FlagSchema) bool { return flag.Name == "wait" }) {
		t.Fatal("wrapper flag lost")
	}
	for member := range catalog.Members("StartSandboxInstanceRequest") {
		if member.Disabled {
			continue
		}
		if slices.Contains(schema.RequestSchema.Required, member.Name) != member.Required {
			t.Errorf("request-only required status lost for %s", member.Name)
		}
		property, ok := schema.RequestSchema.Properties[member.Name]
		if !ok || property.Type != cmdschema.RequestPropertyType(member.Type) || property.CliFlag != nil {
			t.Errorf("request-only %s: property=%+v present=%v", member.Name, property, ok)
		}
	}
	api.DisableRequestFlag = true
	cmdschema.ApplyAPIRequest(&schema, api)
	if len(schema.RequestSchema.Properties) != 0 {
		t.Fatal("wrapper without --request exposed fields it cannot accept")
	}
}
