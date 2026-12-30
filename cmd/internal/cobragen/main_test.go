package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch"
)

func TestBindingUsesExplicitHelpAndOptionalPositionals(t *testing.T) {
	a := &apimeta.ActionMapping{Command: "future.get", Request: "Request", Response: "Response", Effects: []string{"read:future"}, Fields: map[string]*apimeta.FieldMapping{"ResourceId": {Positional: true}}}
	spec := &apimeta.Spec{Objects: map[string]*apimeta.Object{"Request": {Members: []apimeta.Member{{Name: "ResourceId", Type: "string"}, {Name: "Value", Type: "string", Document: "<p>From contract</p>", Required: true}}}}}
	for _, optional := range []bool{false, true} {
		a.Fields["ResourceId"].OptionalPositional = optional
		cmd, err := bindingFor(spec, a, &apimeta.Help{})
		if err != nil {
			t.Fatal(err)
		}
		if len(cmd.Args) != 1 || cmd.Args[0].Required == optional {
			t.Fatalf("optional=%v args=%+v", optional, cmd.Args)
		}
		if cmd.Use != "get" || cmd.Output != "Response response." || cmd.Args[0].Description != "ResourceId." || cmd.Args[0].Repeatable {
			t.Fatalf("unexpected metadata defaults: %+v", cmd)
		}
		if input := cmd.Fields[1].Inputs[0]; input.Usage != "From contract (required)" || input.SchemaUsage != "From contract" {
			t.Fatalf("document fallback: %+v", input)
		}
	}
}

func TestRenderUsesDiskHelpAndIsDeterministic(t *testing.T) {
	root := "../../../api/ags/v20250920"
	stable, err := patch.LoadContract(root, apimeta.Stable)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := patch.LoadContract(root, apimeta.Preview)
	if err != nil {
		t.Fatal(err)
	}
	preview.Help.Commands["gpu.group.list"] = apimeta.CommandHelp{Short: "Modified only in preview", Long: "Help override", Examples: []string{"custom example"}}
	first, err := renderTables(stable, preview)
	if err != nil {
		t.Fatal(err)
	}
	second, err := renderTables(stable, preview)
	if err != nil || !maps.EqualFunc(first, second, bytes.Equal) {
		t.Fatalf("nondeterministic output: %v", err)
	}
	for path, data := range first {
		for _, want := range []string{"Modified only in preview", "Help override", "custom example"} {
			if bytes.Contains(data, []byte(want)) != (path == "internal/apimeta/generated_model_preview.go") {
				t.Errorf("wrong help channel for %q in %s", want, path)
			}
		}
	}
}

func TestProjectReadsCommandMetadataFromContract(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		"api.json": `{
			"actions":{"Fetch":{"input":"Request","output":"Response"}},
			"objects":{"Request":{"members":[{"name":"ItemId","type":"string","member":"string"}]},"Response":{}}
		}`,
		"mapping.yaml": `api_version: v1
groups:
  store.item:
    aliases: [items]
actions:
  Fetch:
    status: mapped
    command: store.item.fetch
    request: Request
    response: Response
    effects: ["read:item", "update:counter"]
    use: "fetch <id>"
    aliases: [get, show]
    fields:
      ItemId:
        positional: true
`,
		"help.json": `{
			"api_version":"v1",
			"groups":{"store.item":{"short":"Items","long":"Manage all items.","examples":["store item fetch one"]}},
			"args":{"item-id":"Item identifier."},
			"commands":{"store.item.fetch":{"output":"Selected items."}}
		}`,
		"api.patch.json": "[]", "mapping.patch.json": "[]", "help.patch.json": "[]",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	contract, err := patch.LoadContract(dir, apimeta.Stable)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := project(contract)
	if err != nil {
		t.Fatal(err)
	}
	cmd := tables.commands["store.item.fetch"]
	if cmd.Use != "fetch <id>" || cmd.Output != "Selected items." ||
		!slices.Equal(cmd.Effects, []string{"read:item", "update:counter"}) || !slices.Equal(cmd.Aliases, []string{"get", "show"}) {
		t.Errorf("unexpected command metadata: %+v", cmd)
	}
	wantArg := apimeta.ArgSpec{Name: "item-id", Description: "Item identifier.", Required: true}
	if !slices.Equal(cmd.Args, []apimeta.ArgSpec{wantArg}) {
		t.Errorf("unexpected args: %+v", cmd.Args)
	}
	g := tables.groups["store.item"].Spec
	if g.Use != "item" || g.Short != "Items" || g.Long != "Manage all items." ||
		!slices.Equal(g.Aliases, []string{"items"}) || !slices.Equal(g.Examples, []string{"store item fetch one"}) {
		t.Errorf("unexpected group metadata: %+v", g)
	}
	if root := tables.groups["store"].Spec; root.Short != "Manage store" || len(root.Aliases) != 0 {
		t.Errorf("unexpected group defaults: %+v", root)
	}
}
