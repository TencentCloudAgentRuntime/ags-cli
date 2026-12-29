package apimeta_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	apimetapatch "github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func loadCheckedIn(t *testing.T) (*apimeta.Spec, *apimeta.Mapping) {
	t.Helper()
	root := filepath.Join("..", "..")
	contract, err := apimetapatch.LoadContract(filepath.Join(root, "api", "ags", "v20250920"), apimeta.ActiveChannel())
	if err != nil {
		t.Fatal(err)
	}
	spec, mapping := contract.Spec, contract.Mapping
	return spec, mapping
}

// TestCheckedInMappingIsValid runs the mapping invariants against the
// committed spec + mapping. With NextPlan §8 mapping is by-need: it
// must validate clean even when most fields are not listed.
func TestCheckedInMappingIsValid(t *testing.T) {
	testchannel.Both(t, testCheckedInMappingIsValid)
}

func testCheckedInMappingIsValid(t *testing.T) {
	spec, mapping := loadCheckedIn(t)
	issues := mapping.Validate(spec)
	if len(issues) > 0 {
		for _, i := range issues {
			t.Errorf("mapping invariant violation: %s", i)
		}
	}
}

// TestRawOnlyAndDeferredRequireReason locks in the contract that
// raw_only / deferred_with_reason actions document why they are not
// exposed as resource commands.
func TestRawOnlyAndDeferredRequireReason(t *testing.T) {
	testchannel.Both(t, testRawOnlyAndDeferredRequireReason)
}

func testRawOnlyAndDeferredRequireReason(t *testing.T) {
	_, mapping := loadCheckedIn(t)
	for _, n := range mapping.SortedActionNames() {
		a := mapping.Actions[n]
		switch a.Status {
		case apimeta.StatusRawOnly, apimeta.StatusDeferredOnly:
			if a.Reason == "" {
				t.Errorf("%s: status=%s requires reason", n, a.Status)
			}
		}
	}
}

// TestMappingDetectsStaleAction verifies STALE_MAPPING fires when a
// mapping entry references an action absent from the spec.
func TestMappingDetectsStaleAction(t *testing.T) {
	testchannel.Both(t, testMappingDetectsStaleAction)
}

func testMappingDetectsStaleAction(t *testing.T) {
	spec, mapping := loadCheckedIn(t)
	mapping.Actions["MadeUpAction"] = &apimeta.ActionMapping{Name: "MadeUpAction", Status: apimeta.StatusMapped, Command: "fake"}
	issues := mapping.Validate(spec)
	if !hasIssueCode(issues, "STALE_MAPPING") {
		t.Fatalf("expected STALE_MAPPING, got %v", issues)
	}
}

// TestMappingDetectsStaleField verifies STALE_FIELD fires when a
// mapping field references a member the spec does not declare. This is
// the drift detector kept after MISSING_FIELD was relaxed.
func TestMappingDetectsStaleField(t *testing.T) {
	testchannel.Both(t, testMappingDetectsStaleField)
}

func testMappingDetectsStaleField(t *testing.T) {
	spec, mapping := loadCheckedIn(t)
	a := mapping.Actions["StartSandboxInstance"]
	if a.Fields == nil {
		a.Fields = map[string]*apimeta.FieldMapping{}
	}
	a.Fields["NoSuchField"] = &apimeta.FieldMapping{Flag: "no-such-field"}
	issues := mapping.Validate(spec)
	if !hasIssueCode(issues, "STALE_FIELD") {
		t.Fatalf("expected STALE_FIELD, got %v", issues)
	}
}

// TestMappingDetectsAliasShorthandConflict verifies SHORTHAND_CONFLICT
// catches two members claiming the same shorthand within one command.
func TestMappingDetectsAliasShorthandConflict(t *testing.T) {
	testchannel.Both(t, testMappingDetectsAliasShorthandConflict)
}

func testMappingDetectsAliasShorthandConflict(t *testing.T) {
	spec, mapping := loadCheckedIn(t)
	a := mapping.Actions["StartSandboxInstance"]
	if a.Fields == nil {
		a.Fields = map[string]*apimeta.FieldMapping{}
	}
	if a.Fields["ToolName"] == nil {
		a.Fields["ToolName"] = &apimeta.FieldMapping{}
	}
	a.Fields["ToolName"].Shorthand = "x"
	// Add a second field that uses the same shorthand. ClientToken is a
	// real spec member of StartSandboxInstanceRequest with no default
	// shorthand.
	a.Fields["ClientToken"] = &apimeta.FieldMapping{Shorthand: "x"}
	issues := mapping.Validate(spec)
	if !hasIssueCode(issues, "SHORTHAND_CONFLICT") {
		t.Fatalf("expected SHORTHAND_CONFLICT, got %v", issues)
	}
}

// TestExcludedWithFlagIsRejected verifies EXCLUDED_WITH_FLAG fires
// when a field is marked excluded and still declares flag/shorthand/
// aliases/positional.
func TestExcludedWithFlagIsRejected(t *testing.T) {
	testchannel.Both(t, testExcludedWithFlagIsRejected)
}

func testExcludedWithFlagIsRejected(t *testing.T) {
	spec, mapping := loadCheckedIn(t)
	a := mapping.Actions["StartSandboxInstance"]
	if a.Fields == nil {
		a.Fields = map[string]*apimeta.FieldMapping{}
	}
	a.Fields["ClientToken"] = &apimeta.FieldMapping{
		Excluded: true,
		Flag:     "client-token",
	}
	issues := mapping.Validate(spec)
	if !hasIssueCode(issues, "EXCLUDED_WITH_FLAG") {
		t.Fatalf("expected EXCLUDED_WITH_FLAG, got %v", issues)
	}
}

// TestFlagConflictWhenAliasShadowsAnotherCanonical verifies that an
// alias colliding with another field's canonical kebab-case flag is a
// hard error.
func TestFlagConflictWhenAliasShadowsAnotherCanonical(t *testing.T) {
	testchannel.Both(t, testFlagConflictWhenAliasShadowsAnotherCanonical)
}

func testFlagConflictWhenAliasShadowsAnotherCanonical(t *testing.T) {
	spec, mapping := loadCheckedIn(t)
	a := mapping.Actions["StartSandboxInstance"]
	if a.Fields == nil {
		a.Fields = map[string]*apimeta.FieldMapping{}
	}
	// ToolId already gets canonical "tool-id" from the spec. Force
	// ToolName to declare alias "tool-id" -> conflict.
	if a.Fields["ToolName"] == nil {
		a.Fields["ToolName"] = &apimeta.FieldMapping{}
	}
	a.Fields["ToolName"].Aliases = append(a.Fields["ToolName"].Aliases, "tool-id")
	issues := mapping.Validate(spec)
	if !hasIssueCode(issues, "FLAG_CONFLICT") {
		t.Fatalf("expected FLAG_CONFLICT, got %v", issues)
	}
}

// TestMissingMappingForUnknownAction asserts MISSING_MAPPING fires for
// spec actions absent from mapping.yaml.
func TestMissingMappingForUnknownAction(t *testing.T) {
	testchannel.Both(t, testMissingMappingForUnknownAction)
}

func testMissingMappingForUnknownAction(t *testing.T) {
	spec, mapping := loadCheckedIn(t)
	// Pretend an action exists in spec without a mapping entry by
	// removing one and validating.
	delete(mapping.Actions, "DescribeAPIKeyList")
	issues := mapping.Validate(spec)
	if !hasIssueCode(issues, "MISSING_MAPPING") {
		t.Fatalf("expected MISSING_MAPPING, got %v", issues)
	}
}

// TestOverrideFlagEqualsDefaultWarns verifies that explicitly setting
// the same flag the generator would derive surfaces as a soft warning
// (Severity == "warning") rather than failing CI. NextPlan §8.4 / §8.8
// mandate this advisory behaviour to keep mapping.yaml clean.
func TestOverrideFlagEqualsDefaultWarns(t *testing.T) {
	testchannel.Both(t, testOverrideFlagEqualsDefaultWarns)
}

func testOverrideFlagEqualsDefaultWarns(t *testing.T) {
	spec, mapping := loadCheckedIn(t)
	a := mapping.Actions["StartSandboxInstance"]
	if a.Fields == nil {
		a.Fields = map[string]*apimeta.FieldMapping{}
	}
	// 'tool-id' is the canonical kebab-case for ToolId; declaring it
	// explicitly should warn but not fail.
	a.Fields["ToolId"] = &apimeta.FieldMapping{Flag: "tool-id"}
	issues := mapping.Validate(spec)
	var found *apimeta.Issue
	for i := range issues {
		if issues[i].Code == "OVERRIDE_FLAG_EQUALS_DEFAULT" {
			found = &issues[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected OVERRIDE_FLAG_EQUALS_DEFAULT, got %v", issues)
	}
	if found.IsError() {
		t.Errorf("OVERRIDE_FLAG_EQUALS_DEFAULT must be a warning, not an error: %#v", *found)
	}
	// Sanity: no real error issues should appear from this scenario alone.
	for _, i := range issues {
		if i.IsError() {
			t.Errorf("unexpected error severity issue: %s", i.String())
		}
	}
}

func hasIssueCode(issues []apimeta.Issue, code string) bool {
	for _, i := range issues {
		if i.Code == code {
			return true
		}
	}
	return false
}

func TestOptionalPositionalMapping(t *testing.T) {
	testchannel.Both(t, testOptionalPositionalMapping)
}

func testOptionalPositionalMapping(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		positional, excluded bool
		valid                bool
	}{
		{"positional", true, false, true}, {"flag", false, false, false}, {"excluded", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, mapping := loadCheckedIn(t)
			field := mapping.Actions["DescribePreCacheImageTask"].Fields["ImageDigest"]
			field.Positional, field.Excluded, field.OptionalPositional = tc.positional, tc.excluded, true
			invalid := false
			for _, issue := range mapping.Validate(spec) {
				if issue.Code == "INVALID_OPTIONAL_POSITIONAL" {
					invalid = true
				}
			}
			if invalid == tc.valid {
				t.Fatalf("valid=%v invalid=%v", tc.valid, invalid)
			}
		})
	}
	catalog := apimeta.Get()
	binding, ok := catalog.Binding("pre-cache-image-task.get")
	if !ok || len(binding.Args) != 1 || binding.Args[0].Required || binding.Args[0].Name != "image-digest" {
		t.Fatal("generated catalog lost optional positional mapping")
	}
}

func TestMappedCommandMetadata(t *testing.T) {
	spec := &apimeta.Spec{
		Actions: map[string]apimeta.Action{"Fetch": {Input: "Request"}},
		Objects: map[string]*apimeta.Object{"Request": {Members: []apimeta.Member{{Name: "ItemId"}}}},
	}
	for _, tc := range []struct {
		name, code string
		change     func(*apimeta.ActionMapping)
	}{
		{"missing", "MISSING_EFFECTS", func(a *apimeta.ActionMapping) { a.Effects = nil }},
		{"empty", "MISSING_EFFECTS", func(a *apimeta.ActionMapping) { a.Effects = []string{} }},
		{"unknown kind", "INVALID_EFFECT", func(a *apimeta.ActionMapping) { a.Effects = []string{"read:item", "list:item"} }},
		{"empty resource", "INVALID_EFFECT", func(a *apimeta.ActionMapping) { a.Effects = []string{"read:  "} }},
		{"duplicate", "DUPLICATE_EFFECT", func(a *apimeta.ActionMapping) { a.Effects = []string{"read:item", "read:item"} }},
		{"trimmed duplicate", "DUPLICATE_EFFECT", func(a *apimeta.ActionMapping) { a.Effects = []string{"read:item", "read: item "} }},
		{"tab separator", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = "fetch\t<id>" }},
		{"newline", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = "fetch <id>\nnext" }},
		{"carriage return", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = "fetch <id>\rnext" }},
		{"delete control", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = "fetch <i\x7fd>" }},
		{"next line", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = "fetch <i\u0085d>" }},
		{"control sequence introducer", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = "fetch <i\u009bd>" }},
		{"line separator", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = "fetch <i\u2028d>" }},
		{"paragraph separator", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = "fetch <i\u2029d>" }},
		{"unicode separator", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = "fetch\u00a0<id>" }},
		{"wrong command", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = "fetch-all <id>" }},
		{"leading whitespace", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = " fetch" }},
		{"trailing whitespace", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = "fetch <id> " }},
		{"whitespace only", "INVALID_USE", func(a *apimeta.ActionMapping) { a.Use = " " }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			action := &apimeta.ActionMapping{
				Status: apimeta.StatusMapped, Command: "store.item.fetch", Request: "Request",
				Use: "fetch <id>", Effects: []string{"read:item"},
				Fields: map[string]*apimeta.FieldMapping{"ItemId": {Positional: true}},
			}
			mapping := &apimeta.Mapping{Actions: map[string]*apimeta.ActionMapping{"Fetch": action}}
			tc.change(action)
			issues := mapping.Validate(spec)
			for _, issue := range issues {
				if issue.Code == tc.code && issue.IsError() && issue.Action == "Fetch" {
					return
				}
			}
			t.Fatalf("want error %s, got %v", tc.code, issues)
		})
	}
}

func TestUnmappedCommandMetadata(t *testing.T) {
	spec := &apimeta.Spec{Actions: map[string]apimeta.Action{"Fetch": {}}}
	for _, status := range []string{apimeta.StatusRawOnly, apimeta.StatusDeferredOnly} {
		for _, action := range []*apimeta.ActionMapping{
			{Effects: []string{"read:item"}}, {Aliases: []string{"f"}}, {Use: "fetch"},
			{Effects: []string{}}, {Aliases: []string{}},
		} {
			action.Status, action.Reason = status, "no resource command"
			mapping := &apimeta.Mapping{Actions: map[string]*apimeta.ActionMapping{"Fetch": action}}
			if issues := mapping.Validate(spec); !hasIssueCode(issues, "UNEXPECTED_METADATA") {
				t.Errorf("expected UNEXPECTED_METADATA for %+v, got %v", action, issues)
			}
		}
	}
}

func TestMappedGroupsAndAliases(t *testing.T) {
	spec := &apimeta.Spec{Actions: map[string]apimeta.Action{"Fetch": {}}}
	action := &apimeta.ActionMapping{Status: apimeta.StatusMapped, Command: "store.item.fetch", Effects: []string{"read:item"}}
	mapping := &apimeta.Mapping{Actions: map[string]*apimeta.ActionMapping{"Fetch": action}}
	for _, id := range []string{"store", "store.item", "item", "store.item.fetch", "unknown"} {
		mapping.Groups = map[string]*apimeta.GroupMapping{id: {Aliases: []string{"s"}}}
		wantStale := id != "store" && id != "store.item"
		if issues := mapping.Validate(spec); hasIssueCode(issues, "STALE_GROUP") != wantStale {
			t.Errorf("group %q: want stale=%v, got %v", id, wantStale, issues)
		}
	}
	group := &apimeta.GroupMapping{}
	mapping.Groups = map[string]*apimeta.GroupMapping{"store.item": group}
	for _, tc := range []struct {
		aliases                      []string
		invalidCommand, invalidGroup bool
	}{
		{nil, false, true},
		{[]string{""}, true, true},
		{[]string{"x "}, true, true},
		{[]string{"get me"}, true, true},
		{[]string{"--remove"}, true, true},
		{[]string{"get\u00a0me"}, true, true},
		{[]string{"get\x7fme"}, true, true},
		{[]string{"get\u0085me"}, true, true},
		{[]string{"get\u009bme"}, true, true},
		{[]string{"get\u2028me"}, true, true},
		{[]string{"get\u2029me"}, true, true},
		{[]string{" x"}, true, true},
		{[]string{"x", "x"}, true, true},
		{[]string{"item"}, false, true},
		{[]string{"fetch"}, true, false},
		{[]string{"x", "y"}, false, false},
	} {
		action.Aliases, group.Aliases = tc.aliases, tc.aliases
		issues := mapping.Validate(spec)
		if hasIssueCode(issues, "INVALID_ALIAS") != tc.invalidCommand ||
			hasIssueCode(issues, "INVALID_GROUP_ALIAS") != tc.invalidGroup {
			t.Errorf("unexpected validation for aliases %q: %v", tc.aliases, issues)
		}
	}
}

func TestSiblingAliasConflicts(t *testing.T) {
	spec := &apimeta.Spec{Actions: map[string]apimeta.Action{"Get": {}, "List": {}, "Nested": {}, "Other": {}}}
	for _, tc := range []struct{ name, commandAlias, groupAlias, want string }{
		{"command name", "list", "i", "ALIAS_CONFLICT"},
		{"command alias", "ls", "i", "ALIAS_CONFLICT"},
		{"implicit group name", "other", "i", "ALIAS_CONFLICT"},
		{"group alias", "i", "i", "ALIAS_CONFLICT"},
		{"group shadows command", "g", "get", "GROUP_ALIAS_CONFLICT"},
		{"group shadows group", "g", "other", "GROUP_ALIAS_CONFLICT"},
		{"separate parents", "show", "i", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mapping := &apimeta.Mapping{
				Actions: map[string]*apimeta.ActionMapping{
					"Get":    {Status: apimeta.StatusMapped, Command: "store.get", Aliases: []string{tc.commandAlias}, Effects: []string{"read:item"}},
					"List":   {Status: apimeta.StatusMapped, Command: "store.list", Aliases: []string{"ls"}, Effects: []string{"read:item"}},
					"Nested": {Status: apimeta.StatusMapped, Command: "store.item.show", Effects: []string{"read:item"}},
					"Other":  {Status: apimeta.StatusMapped, Command: "store.other.show", Effects: []string{"read:item"}},
				},
				Groups: map[string]*apimeta.GroupMapping{"store.item": {Aliases: []string{tc.groupAlias}}},
			}
			issues := mapping.Validate(spec)
			if tc.want == "" && len(issues) != 0 || tc.want != "" && !hasIssueCode(issues, tc.want) {
				t.Errorf("want %q, got %v", tc.want, issues)
			}
		})
	}
}

func TestMappingRejectsRepeatableField(t *testing.T) {
	_, err := apimetapatch.ParseMapping([]byte(`actions:
  Fetch:
    fields:
      ItemId:
        positional: true
        repeatable: true
`))
	if err == nil || !strings.Contains(err.Error(), "repeatable") {
		t.Fatalf("expected unknown repeatable field, got %v", err)
	}
}
