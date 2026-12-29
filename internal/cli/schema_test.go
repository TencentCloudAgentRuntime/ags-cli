package cli

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
	"github.com/spf13/cobra"
)

func TestFinalizeSchemaDerivesUnsupportedOutput(t *testing.T) {
	for _, tc := range []struct {
		name         string
		supportsJSON bool
		supportsNDJ  bool
		want         bool
	}{
		{name: "text only", want: true},
		{name: "NDJSON without JSON", supportsNDJ: true, want: true},
		{name: "JSON without NDJSON", supportsJSON: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := finalizeSchema(CommandSchema{Kind: "command", SupportsJson: tc.supportsJSON, SupportsNdjson: tc.supportsNDJ})
			if got := slices.Contains(schema.Failures, "UNSUPPORTED_OUTPUT"); got != tc.want {
				t.Errorf("UNSUPPORTED_OUTPUT declared = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestRequestRequiresFlagWithAnyOf(t *testing.T) {
	for _, tc := range []struct {
		name     string
		required []string
		branches []RequirementSchema
		want     bool
	}{
		{name: "all branches require flags", branches: []RequirementSchema{{Required: []string{"ToolName"}}, {Required: []string{"InstanceId", "ToolId"}}}, want: true},
		{name: "one branch only requires positionals", branches: []RequirementSchema{{Required: []string{"ToolName"}}, {Required: []string{"InstanceId"}}}},
		{name: "one branch requires nothing", branches: []RequirementSchema{{Required: []string{"ToolName"}}, {}}},
		{name: "top-level flag is required despite optional branch", required: []string{"ToolName"}, branches: []RequirementSchema{{}}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := CommandSchema{
				Args:          []ArgSchema{{Name: "InstanceId"}},
				RequestSchema: &RequestSchema{Required: tc.required, AnyOf: tc.branches},
			}
			if got := requestRequiresFlag(schema); got != tc.want {
				t.Errorf("requestRequiresFlag = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestBuildSchemaCatalogUsesRenderedCommandExamples(t *testing.T) {
	root := &cobra.Command{Use: "agr"}
	root.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "Show a resource",
		Run:   func(*cobra.Command, []string) {},
		Example: exampleBlocks(
			"agr show resource-1",
			"agr show resource-1 -o json\nagr show resource-2 -o json",
		),
	})

	schema, ok := lookupSchema(root, "show")
	if !ok {
		t.Fatal("show schema not found")
	}
	want := []string{
		"agr show resource-1",
		"agr show resource-1 -o json\nagr show resource-2 -o json",
	}
	if !reflect.DeepEqual(schema.Examples, want) {
		t.Fatalf("Examples = %#v, want %#v", schema.Examples, want)
	}
}

func TestSchemaCatalogLeafExamplesMatchHelp(t *testing.T) {
	root := RootCmd()
	catalog := buildSchemaCatalog(root)
	helpSchema, ok := catalog.byName["help"]
	if !ok {
		t.Fatal("help schema not found")
	}
	wantHelpExamples := []string{"agr help instance create", "agr help schema"}
	if !reflect.DeepEqual(helpSchema.Examples, wantHelpExamples) {
		t.Fatalf("help Examples = %#v, want %#v", helpSchema.Examples, wantHelpExamples)
	}

	walkPublicCommands(root, func(cmd *cobra.Command) {
		if cmd.HasAvailableSubCommands() {
			return
		}
		commandID := canonicalCommandID(cmd)
		schema, ok := catalog.byName[commandID]
		if !ok {
			t.Errorf("schema for %s not found", commandID)
			return
		}

		wantCount := strings.Count(cmd.Example, "Example - ")
		if len(schema.Examples) != wantCount {
			t.Errorf("%s schema has %d examples, help has %d", commandID, len(schema.Examples), wantCount)
			return
		}
		for _, example := range schema.Examples {
			for _, line := range strings.Split(example, "\n") {
				line = strings.TrimSpace(line)
				if line != "" && !strings.Contains(cmd.Example, line) {
					t.Errorf("%s schema example line %q is missing from help", commandID, line)
				}
			}
		}
	})
}

// A command that exists only in the Cobra tree (no registered schema seed) still
// gets a usable schema entry and stays discoverable through explain, so adding a
// descriptor for a previously unseeded command cannot silently drop it from the
// machine-readable catalog.
func TestUnseededCobraCommandStillDerivesAndExplains(t *testing.T) {
	const commandID = "zz-unseeded-invariant"
	synthetic := &cobra.Command{
		Use:   commandID,
		Short: "A command only the Cobra tree knows about",
		Run:   func(*cobra.Command, []string) {},
	}
	root := RootCmd()
	root.AddCommand(synthetic)
	invalidateSchemaCatalog()
	t.Cleanup(func() { root.RemoveCommand(synthetic); invalidateSchemaCatalog() })

	catalog := buildSchemaCatalog(root)
	schema, ok := catalog.byName[commandID]
	if !ok {
		t.Fatalf("%s is missing from the catalog", commandID)
	}
	if schema.Kind != "command" {
		t.Fatalf("%s Kind = %q, want command", commandID, schema.Kind)
	}
	if !slices.Contains(schema.Failures, "INVALID_USAGE") {
		t.Fatalf("%s Failures = %v, want INVALID_USAGE (finalizeSchema must still run)", commandID, schema.Failures)
	}

	// deriveCommandSchema produced that entry; assert its own contract.
	derived := deriveCommandSchema(cobraCommandForTest(t, root, commandID), commandID)
	if derived.Kind != "command" {
		t.Fatalf("deriveCommandSchema Kind = %q, want command", derived.Kind)
	}

	for _, code := range []string{"INVALID_USAGE", "USAGE"} {
		explained := explainCodeData(code)
		if explained.Code != code || explained.Kind != "usage" || explained.Meaning == "" || len(explained.Fix) == 0 {
			t.Fatalf("incomplete explanation for %s: %+v", code, explained)
		}
		if !slices.Contains(explained.AffectedCommands, commandID) {
			t.Errorf("explainCodeData(%s).AffectedCommands is missing %s", code, commandID)
		}
	}
}

// cobraCommandForTest resolves a command ID under root.
func cobraCommandForTest(t *testing.T, root *cobra.Command, commandID string) *cobra.Command {
	t.Helper()
	cmd, rest, err := root.Find(strings.Split(commandID, "."))
	if err != nil || len(rest) > 0 || cmd == nil {
		t.Fatalf("resolve %s: %v", commandID, err)
	}
	return cmd
}

func TestRequiredFlagSchema(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		reg, err := commands.Registry()
		if err != nil {
			t.Fatal(err)
		}
		for _, def := range slices.Concat(reg.Defs(), builtinSchemaDefs) {
			if def.Spec.Hidden {
				continue
			}
			cmd, err := cmdtree.BuildCommand(def, command.Deps{})
			if err != nil {
				t.Fatalf("build %s: %v", def.Spec.ID, err)
			}
			schema := finalizeSchema(schemaFromDef(def))
			for _, flag := range def.Spec.Flags {
				if flag.Hidden {
					continue
				}
				i := slices.IndexFunc(schema.Flags, func(f FlagSchema) bool { return f.Name == flag.Name })
				if i < 0 || schema.Flags[i].Required != flag.Required {
					t.Errorf("%s --%s: schema must project Required=%t", schema.Name, flag.Name, flag.Required)
				}
				usage := strings.ToLower(flag.Usage)
				if !strings.Contains(usage, "(required") || strings.Contains(usage, "(required unless") || flag.Required {
					continue
				}
				// Generated fields can be required in flag mode yet replaceable
				// by --request. Verify the mapping before accepting that case.
				if !flag.Generated || !schema.SupportsRequest || !requestRequiresMappedFlag(schema, flag.Name) {
					t.Errorf("%s --%s says required but lacks Required", schema.Name, flag.Name)
				}
			}
			for _, flag := range schema.Flags {
				if !flag.Required {
					continue
				}
				if schema.SupportsRequest || !slices.Contains(schema.Failures, "MISSING_REQUIRED_FLAG") {
					t.Errorf("%s --%s is required but SupportsRequest=%t Failures=%v", schema.Name, flag.Name, schema.SupportsRequest, schema.Failures)
				}
				if strings.Contains(flag.Description, "(required") || strings.Count(cmd.Flags().Lookup(flag.Name).Usage, "(required") != 1 {
					t.Errorf("%s --%s: only help should mark the description as required, exactly once", schema.Name, flag.Name)
				}
			}
		}
	})
}

func requestRequiresMappedFlag(schema CommandSchema, name string) bool {
	req := schema.RequestSchema
	if req == nil {
		return false
	}
	for member, property := range req.Properties {
		if property.CliFlag == nil || *property.CliFlag != name {
			continue
		}
		// apikey.create enforces --name in its handler only in flag mode.
		if schema.Name == "apikey.create" && member == "Name" && name == "name" {
			return true
		}
		if slices.Contains(req.Required, member) {
			return true
		}
		// An unconditional "(required)" must hold in every alternative.
		if len(req.AnyOf) > 0 && !slices.ContainsFunc(req.AnyOf, func(branch RequirementSchema) bool {
			return !slices.Contains(branch.Required, member)
		}) {
			return true
		}
	}
	return false
}

func TestSchemaFromDescriptorInfersEffects(t *testing.T) {
	tests := []struct {
		name               string
		effects            []string
		conditionalEffects []string
		localMutation      bool
		localOnly          bool
		conditionalCreate  bool
		source             string
		api                *command.APIBinding
		mutation           bool
		createsResource    bool
		requiresAuth       bool
	}{
		{
			name:            "create effect",
			effects:         []string{"create:tool"},
			mutation:        true,
			createsResource: true,
			requiresAuth:    true,
		},
		{
			name:         "delete effect",
			effects:      []string{"delete:apikey"},
			mutation:     true,
			requiresAuth: true,
		},
		{
			name:         "update effect",
			effects:      []string{"update:identity"},
			mutation:     true,
			requiresAuth: true,
		},
		{name: "conditional create", conditionalEffects: []string{"create:*"}, mutation: true, conditionalCreate: true, requiresAuth: true},
		{name: "unconditional create wins", effects: []string{"create:tool"}, conditionalEffects: []string{"create:instance"}, mutation: true, createsResource: true, requiresAuth: true},
		{name: "conditional update", effects: []string{"read:instance"}, conditionalEffects: []string{"update:instance"}, mutation: true, requiresAuth: true},
		{name: "conditional delete", conditionalEffects: []string{"delete:*"}, mutation: true, requiresAuth: true},
		{name: "conditional read", conditionalEffects: []string{"read:instance"}, requiresAuth: true},
		{name: "local configuration change", localMutation: true, mutation: true},
		{name: "local workflow", source: command.SourceWorkflow, effects: []string{"update:instance"}, localOnly: true, mutation: true},
		{
			name: "no effect",
		},
		{
			// Workflow commands always hit the cloud control plane, so they
			// require auth even with no declared side-effects.
			name:         "workflow source without effects",
			source:       command.SourceWorkflow,
			requiresAuth: true,
		},
		{
			// A non-workflow source with no effects or API metadata must stay auth-free.
			name:   "apicli source without effects",
			source: command.SourceAPICli,
		},
		{
			// API-backed read commands call the authenticated control plane
			// even though they declare no effects.
			name:         "api metadata without effects",
			source:       command.SourceAPICli,
			api:          &command.APIBinding{},
			requiresAuth: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			schema := schemaFromDef(command.Def{
				Source: tt.source,
				API:    tt.api,
				Spec: command.Spec{
					ID:            "test.command",
					Output:        command.OutputSpec{Effects: tt.effects, ConditionalEffects: tt.conditionalEffects},
					LocalOnly:     tt.localOnly,
					LocalMutation: tt.localMutation,
					SupportsJSON:  true,
				},
			})

			if schema.Mutation != tt.mutation {
				t.Fatalf("Mutation = %v, want %v", schema.Mutation, tt.mutation)
			}
			if schema.CreatesResource != tt.createsResource {
				t.Fatalf("CreatesResource = %v, want %v", schema.CreatesResource, tt.createsResource)
			}
			if schema.ConditionalCreatesResource != tt.conditionalCreate {
				t.Fatalf("ConditionalCreatesResource = %v, want %v", schema.ConditionalCreatesResource, tt.conditionalCreate)
			}
			if schema.RequiresAuth != tt.requiresAuth {
				t.Fatalf("RequiresAuth = %v, want %v", schema.RequiresAuth, tt.requiresAuth)
			}
		})
	}
}
