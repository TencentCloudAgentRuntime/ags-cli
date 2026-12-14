package apimeta_test

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	apimetapatch "github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func loadInputs(t *testing.T) *apimetapatch.Contract {
	t.Helper()
	root := filepath.Join("..", "..")
	contract, err := apimetapatch.LoadContract(filepath.Join(root, "api", "ags", "v20250920"), apimeta.ActiveChannel())
	if err != nil {
		t.Fatal(err)
	}
	return contract
}

func TestGenerate_FlagsContainBaseLongFlags(t *testing.T) {
	testchannel.Both(t, testGenerate_FlagsContainBaseLongFlags)
}

func testGenerate_FlagsContainBaseLongFlags(t *testing.T) {
	contract := loadInputs(t)
	flags := apimeta.BuildFlags(contract.Spec, contract.Mapping, contract.Help)
	have := map[string]bool{}
	for _, f := range flags.Flags {
		have[f.Action+"|"+f.Field+"|"+f.Flag] = true
	}
	expectations := []struct{ action, field, flag string }{
		{"StartSandboxInstance", "ToolName", "tool-name"},
		{"StartSandboxInstance", "ToolId", "tool-id"},
		{"StartSandboxInstance", "MountOptions", "mount-options"},
		{"PauseSandboxInstance", "Memory", "memory"},
		{"ResumeSandboxInstance", "Timeout", "timeout"},
		{"CreateSandboxTool", "StorageMounts", "storage-mounts"},
		{"CreateSandboxTool", "NetworkConfiguration", "network-configuration"},
		{"CreatePreCacheImageTask", "Image", "image"},
	}
	for _, e := range expectations {
		key := e.action + "|" + e.field + "|" + e.flag
		if !have[key] {
			t.Errorf("missing generated flag: %s -> --%s", e.field, e.flag)
		}
	}
}

func TestSpecIncludesLatestStorageContract(t *testing.T) {
	testchannel.Both(t, testSpecIncludesLatestStorageContract)
}

func testSpecIncludesLatestStorageContract(t *testing.T) {
	spec := loadInputs(t).Spec
	tests := []struct {
		object string
		field  string
		typeID string
		member string
	}{
		{object: "ResourceConfiguration", field: "Storage", typeID: "string", member: "string"},
		{object: "StorageSource", field: "AgentBucket", typeID: "object", member: "AgentBucketStorageSource"},
		{object: "AgentBucketStorageSource", field: "LibraryId", typeID: "string", member: "string"},
		{object: "AgentBucketStorageSource", field: "SpaceId", typeID: "string", member: "string"},
		{object: "AgentBucketStorageSource", field: "AccessDomain", typeID: "string", member: "string"},
	}
	for _, tt := range tests {
		t.Run(tt.object+"."+tt.field, func(t *testing.T) {
			object := spec.Object(tt.object)
			if object == nil {
				t.Fatalf("object %s is missing", tt.object)
			}
			for _, member := range object.Members {
				if member.Name != tt.field {
					continue
				}
				if member.Type != tt.typeID || member.Member != tt.member {
					t.Fatalf("%s.%s type=%s member=%s", tt.object, tt.field, member.Type, member.Member)
				}
				return
			}
			t.Fatalf("field %s.%s is missing", tt.object, tt.field)
		})
	}
}

func TestGenerate_CoverageMatchesMappingStats(t *testing.T) {
	testchannel.Both(t, testGenerate_CoverageMatchesMappingStats)
}

func testGenerate_CoverageMatchesMappingStats(t *testing.T) {
	contract := loadInputs(t)
	spec, mapping := contract.Spec, contract.Mapping
	rep := apimeta.BuildCoverage(spec, mapping)
	if rep.TotalActions != len(spec.Actions) {
		t.Errorf("TotalActions=%d", rep.TotalActions)
	}
	if rep.MappedActions+rep.RawOnlyActions+rep.DeferredActions != rep.TotalActions {
		t.Errorf("status counts do not add up: %+v", rep)
	}
	if len(rep.UnmappedActions) > 0 {
		t.Errorf("expected no unmapped actions, got %v", rep.UnmappedActions)
	}
}

func TestCatalogIncludesRawOnlyReason(t *testing.T) {
	foundRaw := false
	for a := range apimeta.Get().Actions() {
		if a.Status == apimeta.StatusRawOnly {
			foundRaw = true
			if a.Reason == "" {
				t.Errorf("raw-only action missing reason: %v", a)
			}
		}
	}
	if !foundRaw {
		t.Fatal("expected at least one raw-only action")
	}
}

// Start from the disk contract, so a missing action, nested member, or entire
// request type cannot disappear from both the binding and its validation.
func TestCatalogMatchesDiskRequests(t *testing.T) {
	testchannel.Both(t, testCatalogMatchesDiskRequests)
}

func testCatalogMatchesDiskRequests(t *testing.T) {
	contract := loadInputs(t)
	c := apimeta.Get()
	seen := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		obj := contract.Spec.Object(name)
		if obj == nil || seen[name] {
			return
		}
		seen[name] = true
		var want []apimeta.Member
		for _, m := range obj.Members {
			if m.Disabled {
				continue
			}
			m.Document, m.Example = "", ""
			want = append(want, m)
			visit(m.Member)
		}
		if !c.HasObject(name) || !slices.Equal(slices.Collect(c.Members(name)), want) {
			t.Errorf("request members differ for %s", name)
		}
	}
	for name, action := range contract.Spec.Actions {
		got, ok := c.Action(name)
		if !ok || got.Request != action.Input || got.Response != action.Output {
			t.Errorf("action %s differs from disk: %+v", name, got)
		}
		visit(action.Input)
	}
	if len(slices.Collect(c.Actions())) != len(contract.Spec.Actions) {
		t.Fatal("unexpected runtime actions")
	}
	for id, want := range apimeta.BuildSkeletons(contract.Spec, contract.Mapping).Skeletons {
		if got, ok := c.Skeleton(id); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("skeleton differs for %s", id)
		}
	}
	for id, hint := range contract.Help.MigrationHints {
		if apimeta.MigrationHintFor(id) != hint {
			t.Errorf("missing migration hint for %s", id)
		}
	}
}
