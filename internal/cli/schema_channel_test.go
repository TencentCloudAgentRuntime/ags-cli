package cli

import (
	"slices"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
)

func TestRequestSchemaRetainsFieldsWithoutFlags(t *testing.T) {
	catalog := apimeta.Get()
	// A fully excluded flag set must not erase the --request contract.
	api := apicli.APIDescriptor{API: apicli.APISpec{RequestType: "StartSandboxInstanceRequest"}}
	schema := CommandSchema{Name: "fixture", Flags: []FlagSchema{{Name: "request", Type: "string"}, {Name: "wait", Type: "bool"}}}
	applyAPIRequest(&schema, api)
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
		if !ok || property.Type != requestPropertyType(member.Type) || property.CliFlag != nil {
			t.Errorf("request-only %s: property=%+v present=%v", member.Name, property, ok)
		}
	}
	api.DisableRequestFlag = true
	applyAPIRequest(&schema, api)
	if len(schema.RequestSchema.Properties) != 0 {
		t.Fatal("wrapper without --request exposed fields it cannot accept")
	}
}
