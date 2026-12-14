package main

import (
	"bytes"
	"maps"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch"
)

func TestBindingUsesExplicitHelpAndOptionalPositionals(t *testing.T) {
	a := &apimeta.ActionMapping{Command: "future.get", Request: "Request", Fields: map[string]*apimeta.FieldMapping{"ResourceId": {Positional: true}}}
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
