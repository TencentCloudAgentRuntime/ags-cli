package patch_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch"
)

func contractFixture(t *testing.T, overrides map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"api.json":       effectiveTestBase,
		"api.patch.json": "[]", "mapping.patch.json": "[]", "help.patch.json": "[]",
		"mapping.yaml": "api_version: v1\nactions:\n  ExistingAction:\n    status: mapped\n    command: test.get\n    effects: [read:test]\n    request: ExistingRequest\n    response: ExistingResponse\n    fields: {}\n",
		"help.json":    `{"api_version":"v1","commands":{"test.get":{"short":"Stable help","fields":{"Id":{"inputs":{"id":{"usage":"ID"}}}}}}}`,
	}
	for name, value := range overrides {
		files[name] = value
	}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestContractIndependentOverlays(t *testing.T) {
	dir := contractFixture(t, map[string]string{
		"mapping.patch.json": `[{"op":"add","path":"/actions/ExistingAction/fields/Id","value":{"flag":"identifier"}}]`,
		"help.patch.json":    `[{"op":"test","path":"/commands/test.get/short","value":"Stable help"},{"op":"replace","path":"/commands/test.get/short","value":"Preview help"},{"op":"test","path":"/commands/test.get/fields/Id/inputs","value":{"id":{"usage":"ID"}}},{"op":"replace","path":"/commands/test.get/fields/Id/inputs","value":{"identifier":{"usage":"Preview ID"}}}]`,
	})
	for _, channel := range []apimeta.Channel{apimeta.Stable, apimeta.Preview} {
		c, err := patch.LoadContract(dir, channel)
		if err != nil {
			t.Fatal(err)
		}
		if channel == apimeta.Stable {
			if c.Mapping.Actions["ExistingAction"].Fields["Id"] != nil || c.Help.Commands["test.get"].Short != "Stable help" {
				t.Fatal("overlay leaked into stable")
			}
		} else if c.Mapping.Actions["ExistingAction"].Fields["Id"].Flag != "identifier" || c.Help.Commands["test.get"].Short != "Preview help" {
			t.Fatal("independent mapping/help overlays were not loaded")
		}
	}
}

func TestContractNewActionAndCommandRetention(t *testing.T) {
	dir := contractFixture(t, map[string]string{
		"api.patch.json":     `[{"op":"add","path":"/actions/PreviewAction","value":{"input":"ExistingRequest","output":"ExistingResponse"}}]`,
		"mapping.patch.json": `[{"op":"add","path":"/actions/PreviewAction","value":{"status":"mapped","command":"preview.get","effects":["read:preview"],"request":"ExistingRequest","response":"ExistingResponse"}}]`,
	})
	stable, err := patch.LoadContract(dir, apimeta.Stable)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := patch.LoadContract(dir, apimeta.Preview)
	if err != nil {
		t.Fatal(err)
	}
	if len(stable.Spec.Actions) != 1 || len(preview.Spec.Actions) != 2 {
		t.Fatal("incorrect action projections")
	}
	if err := patch.ValidateCommandRetention(stable, preview); err != nil {
		t.Fatal(err)
	}
	preview.Mapping.Actions["ExistingAction"].Command = "renamed.get"
	if err := patch.ValidateCommandRetention(stable, preview); err == nil {
		t.Fatal("renaming a stable command was accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "mapping.patch.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := patch.LoadContract(dir, apimeta.Preview); err == nil || !strings.Contains(err.Error(), "MISSING_MAPPING") {
		t.Fatalf("missing preview mapping not rejected: %v", err)
	}
}

func TestContractRejectsInvalidMetadataPatches(t *testing.T) {
	for _, overlay := range []string{
		`[{"op":"replace","path":"/api_version","value":"v2"}]`,
		`[{"op":"test","path":"/api_version","value":"wrong"},{"op":"replace","path":"/api_version","value":"v2"}]`,
		`[{"op":"add","path":"/api_version","value":"v2"}]`,
		`[{"op":"move","from":"/commands","path":"/other"}]`,
		`[{"op":"add","path":"/commands/unknown.command","value":{}}]`,
	} {
		dir := contractFixture(t, map[string]string{"help.patch.json": overlay})
		if _, err := patch.LoadContract(dir, apimeta.Preview); err == nil {
			t.Errorf("invalid patch accepted: %s", overlay)
		}
	}
	dir := contractFixture(t, nil)
	if _, err := patch.LoadContract(dir, "dev"); err == nil {
		t.Fatal("invalid channel accepted")
	}
	if err := os.Remove(filepath.Join(dir, "mapping.patch.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := patch.LoadContract(dir, apimeta.Stable); err == nil {
		t.Fatal("missing patch silently ignored")
	}
}

func TestCheckedInContractsBothChannels(t *testing.T) {
	for _, channel := range []apimeta.Channel{apimeta.Stable, apimeta.Preview} {
		if _, err := patch.LoadContract(filepath.Join("..", "..", "..", "api", "ags", "v20250920"), channel); err != nil {
			t.Fatalf("%s: %v", channel, err)
		}
	}
}

func TestMappingYAMLNextLine(t *testing.T) {
	const want = "delete\u0085<instance-id>"
	for _, escape := range []string{`\u0085`, `\N`} {
		data := []byte("actions:\n  Delete:\n    use: \"delete" + escape + "<instance-id>\"\n")
		m, err := patch.ParseMapping(data)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Actions["Delete"].Use; got != want {
			t.Errorf("YAML %s decoded to %q, want %q", escape, got, want)
		}
	}

	// A literal NEL is already folded on the first YAML decode.
	var raw any
	if err := yaml.Unmarshal([]byte("\""+want+"\""), &raw); err != nil {
		t.Fatal(err)
	}
	if raw != "delete <instance-id>" {
		t.Fatalf("unexpected YAML literal NEL handling: %q", raw)
	}
	if _, err := patch.ParseMapping([]byte("actions:\n  Delete:\n    use: \"" + want + "\"\n")); err == nil {
		t.Fatal("literal NEL in YAML silently folded")
	}
	m, err := patch.ParseMappingJSON([]byte(`{"actions":{"Delete":{"use":"` + want + `"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Actions["Delete"].Use; got != want {
		t.Errorf("literal JSON NEL decoded to %q, want %q", got, want)
	}
}

func TestContractRejectsInvalidMappingValues(t *testing.T) {
	const base = `api_version: v1
actions:
  ExistingAction:
    status: mapped
    command: test.delete
    effects: [read:test]
    request: ExistingRequest
    response: ExistingResponse
`
	for _, tc := range []struct{ name, yaml, path, value, want string }{
		{"NEL", `    use: "delete\u0085<instance-id>"`, "/actions/ExistingAction/use", `"delete\u0085<instance-id>"`, "INVALID_USE"},
		{"null groups", "groups: null", "/groups", "null", "groups must not be null"},
		{"bool alias", `    aliases: ["ls", false]`, "/actions/ExistingAction/aliases", `["ls",false]`, "cannot unmarshal bool"},
		{"number alias", "    aliases: [1]", "/actions/ExistingAction/aliases", "[1]", "cannot unmarshal number"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, channel := range []apimeta.Channel{apimeta.Stable, apimeta.Preview} {
				files := map[string]string{"mapping.yaml": base, "help.json": `{"api_version":"v1"}`}
				if channel == apimeta.Stable {
					files["mapping.yaml"] += tc.yaml + "\n"
				} else {
					files["mapping.patch.json"] = `[{"op":"add","path":"` + tc.path + `","value":` + tc.value + `}]`
				}
				_, err := patch.LoadContract(contractFixture(t, files), channel)
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("%s: want %q, got %v", channel, tc.want, err)
				}
			}
		})
	}

	dir := contractFixture(t, map[string]string{
		"mapping.yaml":       base + "groups: {}\n",
		"help.json":          `{"api_version":"v1"}`,
		"mapping.patch.json": `[{"op":"test","path":"/groups","value":{}},{"op":"replace","path":"/groups","value":null}]`,
	})
	if _, err := patch.LoadContract(dir, apimeta.Preview); err == nil || !strings.Contains(err.Error(), "groups must not be null") {
		t.Errorf("guarded replace: expected null groups error, got %v", err)
	}
}

func TestParseMappingRejectsInvalidDocuments(t *testing.T) {
	for _, data := range []string{"null", "[]", "42", `"text"`} {
		if _, err := patch.ParseMapping([]byte(data)); err == nil {
			t.Errorf("accepted YAML root %s", data)
		}
		if _, err := patch.ParseMappingJSON([]byte(data)); err == nil {
			t.Errorf("accepted JSON root %s", data)
		}
	}
	for _, data := range []string{`{} {}`, `{} trailing`, `{"extra":true}`, `{"actions":{"Delete":{"name":"Delete"}}}`} {
		if _, err := patch.ParseMappingJSON([]byte(data)); err == nil {
			t.Errorf("accepted invalid mapping JSON %s", data)
		}
	}
	for data, path := range map[string]string{
		"api_version: null":                               "api_version",
		"actions: null":                                   "actions",
		"groups:\n  test: null":                           "groups.test",
		"actions:\n  Fetch: null":                         "actions.Fetch",
		"actions:\n  Fetch:\n    fields:\n      Id: null": "actions.Fetch.fields.Id",
		"actions:\n  Fetch:\n    status: raw_only\n    aliases: null":             "actions.Fetch.aliases",
		"actions:\n  Fetch:\n    status: deferred_with_reason\n    effects: null": "actions.Fetch.effects",
	} {
		if _, err := patch.ParseMapping([]byte(data)); err == nil || !strings.Contains(err.Error(), path+" must not be null") {
			t.Errorf("expected null error at %s, got %v", path, err)
		}
	}
}

func TestContractRejectsStaleGroupAndArgumentHelp(t *testing.T) {
	const positional = `[{"op":"add","path":"/actions/ExistingAction/fields/Id","value":{"positional":true}}]`
	for _, tc := range []struct {
		name, mappingPatch, help, want string
	}{
		{"unknown group", "[]", `"groups":{"other":{}}`, "unknown group other"},
		{"command as group", "[]", `"groups":{"test.get":{}}`, "unknown group test.get"},
		{"unknown argument", positional, `"args":{"unknown":"Unknown."}`, "unknown positional argument unknown"},
		{"wrong case", positional, `"args":{"Id":"ID."}`, "unknown positional argument Id"},
		{"flag", "[]", `"args":{"id":"ID."}`, "unknown positional argument id"},
		{"empty description", positional, `"args":{"id":" \t "}`, "empty description for positional argument id"},
		{"valid", positional, `"groups":{"test":{"short":"Test"}},"args":{"id":"ID."}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := contractFixture(t, map[string]string{
				"mapping.patch.json": tc.mappingPatch,
				"help.json":          `{"api_version":"v1",` + tc.help + `}`,
			})
			_, err := patch.LoadContract(dir, apimeta.Preview)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

func TestParseMappingRejectsExplicitEmptyUnmappedMetadata(t *testing.T) {
	for _, status := range []string{apimeta.StatusRawOnly, apimeta.StatusDeferredOnly} {
		for _, key := range []string{`use: ""`, "aliases: []", "effects: []"} {
			data := "actions:\n  Fetch:\n    status: " + status + "\n    reason: internal\n    " + key + "\n"
			if _, err := patch.ParseMapping([]byte(data)); err == nil || !strings.Contains(err.Error(), "UNEXPECTED_METADATA") {
				t.Errorf("expected UNEXPECTED_METADATA for %s %s, got %v", status, key, err)
			}
		}
	}
}

func TestContractRejectsNullMetadata(t *testing.T) {
	const action = `"status":"mapped","command":"test.get","request":"ExistingRequest","response":"ExistingResponse"`
	const base = `{"api_version":"v1"}`
	for _, tc := range []struct{ name, key, value, path string }{
		{"effects", "actions", `{"ExistingAction":{` + action + `,"effects":["read:test",null]}}`, "actions.ExistingAction.effects[1]"},
		{"command aliases", "actions", `{"ExistingAction":{` + action + `,"effects":["read:test"],"aliases":["show",null]}}`, "actions.ExistingAction.aliases[1]"},
		{"field aliases", "actions", `{"ExistingAction":{` + action + `,"effects":["read:test"],"fields":{"Id":{"aliases":["i",null]}}}}`, "actions.ExistingAction.fields.Id.aliases[1]"},
		{"input aliases", "actions", `{"ExistingAction":{` + action + `,"effects":["read:test"],"fields":{"Id":{"inputs":[{"flag":"id","aliases":["i",null]}]}}}}`, "actions.ExistingAction.fields.Id.inputs[0].aliases[1]"},
		{"group aliases", "groups", `{"test":{"aliases":["t",null]}}`, "groups.test.aliases[1]"},
		{"group", "groups", `{"test":null}`, "help.groups.test"},
		{"command", "commands", `{"test.get":null}`, "help.commands.test.get"},
		{"argument", "args", `{"id":null}`, "help.args.id"},
		{"migration", "migration_hints", `{"old":null}`, "help.migration_hints.old"},
		{"field", "commands", `{"test.get":{"fields":{"Id":null}}}`, "help.commands.test.get.fields.Id"},
		{"input", "commands", `{"test.get":{"fields":{"Id":{"inputs":{"id":null}}}}}`, "help.commands.test.get.fields.Id.inputs.id"},
		{"command examples", "commands", `{"test.get":{"examples":["test get",null]}}`, "help.commands.test.get.examples[1]"},
		{"group examples", "groups", `{"test":{"examples":[null]}}`, "help.groups.test.examples[0]"},
		{"input values", "commands", `{"test.get":{"fields":{"Id":{"inputs":{"id":{"values":[null]}}}}}}`, "help.commands.test.get.fields.Id.inputs.id.values[0]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, overlay := "help.json", "help.patch.json"
			if !strings.HasPrefix(tc.path, "help.") {
				file, overlay = "mapping.yaml", "mapping.patch.json"
			}
			for _, channel := range []apimeta.Channel{apimeta.Stable, apimeta.Preview} {
				files := map[string]string{file: base}
				if channel == apimeta.Stable {
					files[file] = `{"api_version":"v1","` + tc.key + `":` + tc.value + `}`
				} else {
					files[overlay] = `[{"op":"add","path":"/` + tc.key + `","value":` + tc.value + `}]`
				}
				_, err := patch.LoadContract(contractFixture(t, files), channel)
				if err == nil || !strings.Contains(err.Error(), tc.path+" must not be null") {
					t.Errorf("%s: expected null error at %s, got %v", channel, tc.path, err)
				}
			}
		})
	}
}

func TestParseMappingRejectsNullYAMLSequenceEntries(t *testing.T) {
	for _, value := range []string{"null", "~", "NULL"} {
		data := "actions:\n  Fetch:\n    effects: [read:test, " + value + "]\n"
		if _, err := patch.ParseMapping([]byte(data)); err == nil || !strings.Contains(err.Error(), "actions.Fetch.effects[1] must not be null") {
			t.Errorf("expected null error for %q, got %v", value, err)
		}
	}
}

func TestContractRejectsCaseMismatchedMappingFields(t *testing.T) {
	for _, tc := range []struct {
		name      string
		channel   apimeta.Channel
		overrides map[string]string
		wantField string
	}{
		{
			name:    "stable wrong case command",
			channel: apimeta.Stable,
			overrides: map[string]string{
				"mapping.yaml": "api_version: v1\nactions:\n  ExistingAction:\n    status: mapped\n    Command: test.get\n    request: ExistingRequest\n    response: ExistingResponse\n    effects: [read:test]\n",
			},
			wantField: `"Command"`,
		},
		{
			name:    "stable duplicate case command",
			channel: apimeta.Stable,
			overrides: map[string]string{
				"mapping.yaml": "api_version: v1\nactions:\n  ExistingAction:\n    status: mapped\n    command: test.get\n    Command: test.wrong\n    request: ExistingRequest\n    response: ExistingResponse\n    effects: [read:test]\n",
			},
			wantField: `"Command"`,
		},
		{
			name:    "stable raw_only wrong case empty Use",
			channel: apimeta.Stable,
			overrides: map[string]string{
				"mapping.yaml": "api_version: v1\nactions:\n  ExistingAction:\n    status: raw_only\n    reason: internal\n    Use: \"\"\n",
			},
			wantField: `"Use"`,
		},
		{
			name:    "preview add wrong case Command",
			channel: apimeta.Preview,
			overrides: map[string]string{
				"mapping.patch.json": `[{"op":"add","path":"/actions/ExistingAction/Command","value":"test.wrong"}]`,
			},
			wantField: `"Command"`,
		},
		{
			name:    "stable wrong case Effects overridden unguarded in preview",
			channel: apimeta.Preview,
			overrides: map[string]string{
				"mapping.yaml":       "api_version: v1\nactions:\n  ExistingAction:\n    status: mapped\n    command: test.get\n    request: ExistingRequest\n    response: ExistingResponse\n    Effects: [read:test]\n",
				"mapping.patch.json": `[{"op":"add","path":"/actions/ExistingAction/effects","value":["delete:wrong"]}]`,
			},
			wantField: `"Effects"`,
		},
		{
			name:    "preview wrong case group Aliases and input Flag",
			channel: apimeta.Preview,
			overrides: map[string]string{
				"mapping.patch.json": `[{"op":"add","path":"/actions/ExistingAction/fields/Id","value":{"inputs":[{"Flag":"id"}]}}]`,
			},
			wantField: `"Flag"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := contractFixture(t, tc.overrides)
			_, err := patch.LoadContract(dir, tc.channel)
			if err == nil || !strings.Contains(err.Error(), "unknown field "+tc.wantField) {
				t.Fatalf("expected unknown field %s, got %v", tc.wantField, err)
			}
		})
	}
}

func TestContractRejectsCaseMismatchedHelpFields(t *testing.T) {
	for _, tc := range []struct {
		name      string
		channel   apimeta.Channel
		overrides map[string]string
		wantField string
	}{
		{
			name:    "preview add wrong case group Short",
			channel: apimeta.Preview,
			overrides: map[string]string{
				"help.json":       `{"api_version":"v1","groups":{"test":{"short":"Stable group"}},"commands":{"test.get":{"short":"Stable help"}}}`,
				"help.patch.json": `[{"op":"add","path":"/groups/test/Short","value":"Sneaky"}]`,
			},
			wantField: `"Short"`,
		},
		{
			name:    "preview add wrong case command Output",
			channel: apimeta.Preview,
			overrides: map[string]string{
				"help.json":       `{"api_version":"v1","commands":{"test.get":{"short":"Stable help","output":"Stable output."}}}`,
				"help.patch.json": `[{"op":"add","path":"/commands/test.get/Output","value":"Sneaky"}]`,
			},
			wantField: `"Output"`,
		},
		{
			name:    "stable wrong case group Short overridden unguarded in preview",
			channel: apimeta.Preview,
			overrides: map[string]string{
				"help.json":       `{"api_version":"v1","groups":{"test":{"Short":"Stable group"}},"commands":{"test.get":{"short":"Stable help"}}}`,
				"help.patch.json": `[{"op":"add","path":"/groups/test/short","value":"CHANGED"}]`,
			},
			wantField: `"Short"`,
		},
		{
			name:    "stable wrong case field Description and input Usage",
			channel: apimeta.Stable,
			overrides: map[string]string{
				"help.json": `{"api_version":"v1","commands":{"test.get":{"short":"Stable help","fields":{"Id":{"inputs":{"id":{"Usage":"ID"}}}}}}}`,
			},
			wantField: `"Usage"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := contractFixture(t, tc.overrides)
			_, err := patch.LoadContract(dir, tc.channel)
			if err == nil || !strings.Contains(err.Error(), "unknown field "+tc.wantField) {
				t.Fatalf("expected unknown field %s, got %v", tc.wantField, err)
			}
		})
	}
}
