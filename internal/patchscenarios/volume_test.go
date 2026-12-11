package patchscenarios

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/patchcoverage"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/patchtest"
)

// volumeFaults must each break the registered scenario. A fault that still
// passes means the corresponding assertion is not real evidence.
var volumeFaults = []string{
	"",
	"ignore-volume-ids", "ignore-volume-names", "ignore-volume-filters",
	"ignore-volume-offset", "ignore-volume-limit",
	"ignore-template-ids", "ignore-template-names", "ignore-template-filters",
	"ignore-template-offset", "ignore-template-limit",
	"ignore-client-token", "drop-volume-tags", "drop-template-update", "ignore-update-id", "ignore-empty-tags",
	"drop-volume-storage", "drop-template-spec", "drop-template-link",
	"drop-storage-role", "drop-timestamps",
	"drop-reclaim-policy", "report-mounted-instance",
	"retain-resource",
	"malformed-volume-set", "malformed-template-set",
}

func TestVolumeSetRejectsMalformedLists(t *testing.T) {
	for _, tc := range []struct {
		name string
		data map[string]any
		ok   bool
	}{
		{name: "missing", data: map[string]any{"TotalCount": json.Number("0")}},
		{name: "null", data: map[string]any{"TotalCount": json.Number("0"), "VolumeSet": nil}},
		{name: "object", data: map[string]any{"TotalCount": json.Number("0"), "VolumeSet": map[string]any{}}},
		{name: "string", data: map[string]any{"TotalCount": json.Number("0"), "VolumeSet": "invalid"}},
		{name: "empty-array", data: map[string]any{"TotalCount": json.Number("0"), "VolumeSet": []any{}}, ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := volumeSet(volumeEnvelope{Data: tc.data}, "VolumeSet")
			if (err == nil) != tc.ok {
				t.Fatalf("err=%v, want success=%v", err, tc.ok)
			}
		})
	}
}

// The same registered scenario runs against the real candidate CLI here and
// against the service in the strict patch runner. This fixture is not live evidence.
func TestVolumeLifecycleCandidate(t *testing.T) {
	root := filepath.Clean("../..")
	binary := filepath.Join(t.TempDir(), "agr-preview")
	build := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=false", "-tags=preview", "-o", binary, "./cmd/agr")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, fault := range volumeFaults {
		t.Run("fault="+fault, func(t *testing.T) {
			volumeStorageEnv(t)
			fixture := newVolumeFixture(t, fault)
			server := httptest.NewTLSServer(fixture)
			defer server.Close()
			env := volumeEnv(t, server.URL)
			plan := patchcoverage.Plan{Bindings: []patchcoverage.Binding{
				{Scenario: "volume.lifecycle", Assertions: volumeAssertions},
			}}
			results, err := patchtest.Run(t.Context(), plan, Registry, binary, env)
			if (err != nil) != (fault != "") {
				t.Fatalf("fault %q: err=%v results=%+v", fault, err, results)
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if fault != "retain-resource" && (len(fixture.volumes) > 1 || len(fixture.templates) > 1 || len(fixture.tools) != 0) {
				t.Fatalf("owned resources leaked: volumes=%d templates=%d tools=%d", len(fixture.volumes), len(fixture.templates), len(fixture.tools))
			}
			if fault == "" {
				calls := 0
				for _, result := range results {
					calls += result.Calls
					if result.Cleanup != "pass" {
						t.Fatalf("cleanup did not pass: %+v", results)
					}
				}
				if len(results) != 1 || calls < 50 {
					t.Fatalf("insufficient execution: %+v", results)
				}
			}
		})
	}
	for _, missing := range volumeStorageVars {
		t.Run("missing="+missing, func(t *testing.T) {
			volumeStorageEnv(t)
			t.Setenv(missing, "")
			fixture := newVolumeFixture(t, "")
			server := httptest.NewTLSServer(fixture)
			defer server.Close()
			plan := patchcoverage.Plan{Bindings: []patchcoverage.Binding{
				{Scenario: "volume.lifecycle", Assertions: volumeAssertions},
			}}
			if _, err := patchtest.Run(t.Context(), plan, Registry, binary, volumeEnv(t, server.URL)); err == nil {
				t.Fatalf("missing %s produced a passing run", missing)
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if fixture.calls != 0 {
				t.Fatalf("scenario contacted the service without %s: %d calls", missing, fixture.calls)
			}
		})
	}
	t.Run("creating-volume-and-template-tags", func(t *testing.T) {
		volumeStorageEnv(t)
		fixture := newVolumeFixture(t, "")
		fixture.asyncTags = true
		server := httptest.NewTLSServer(fixture)
		defer server.Close()
		plan := patchcoverage.Plan{Bindings: []patchcoverage.Binding{
			{Scenario: "volume.lifecycle", Assertions: volumeAssertions},
		}}
		results, err := patchtest.Run(t.Context(), plan, Registry, binary, volumeEnv(t, server.URL))
		if err != nil || len(results) != 1 || results[0].Cleanup != "pass" {
			t.Fatalf("asynchronous creation: err=%v results=%+v", err, results)
		}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		if fixture.creatingVolumeLists != 2 || fixture.creatingTemplateLists != 2 {
			t.Fatalf("CREATING readbacks: volumes=%d templates=%d, want 2 each", fixture.creatingVolumeLists, fixture.creatingTemplateLists)
		}
		if len(fixture.volumes) != 1 || len(fixture.templates) != 1 || len(fixture.tools) != 0 {
			t.Fatalf("owned resources leaked: volumes=%d templates=%d tools=%d", len(fixture.volumes), len(fixture.templates), len(fixture.tools))
		}
	})
	t.Run("missing-name-pattern", func(t *testing.T) {
		fixture := newVolumeFixture(t, "")
		server := httptest.NewTLSServer(fixture)
		defer server.Close()
		for _, mode := range []string{"flags", "request"} {
			t.Run(mode, func(t *testing.T) {
				args := []string{"volume-template", "create", "-o", "json"}
				if mode == "flags" {
					args = append(args, "--volume-template-name", "workspace", "--access-mode", "ReadOnlyMany", "--reclaim-policy", "Retain", "--storage-type", "Cfs", "--storage-spec", `{"Cfs":{"FileSystemId":"cfs-fixture","PathPattern":"data/${reuse_key}"}}`)
				} else {
					args = append(args, "--request", `{"VolumeTemplateName":"workspace","AccessMode":"ReadOnlyMany","ReclaimPolicy":"Retain","StorageType":"Cfs","StorageSpec":{"Cfs":{"FileSystemId":"cfs-fixture","PathPattern":"data/${reuse_key}"}}}`)
				}
				cmd := exec.CommandContext(t.Context(), binary, args...)
				cmd.Env = volumeEnv(t, server.URL)
				out, err := cmd.CombinedOutput()
				var result volumeEnvelope
				if json.Unmarshal(out, &result) != nil || result.Failure == nil || result.Failure.Code != "MISSING_REQUIRED_FLAG" ||
					result.Failure.Kind != "usage" || !strings.Contains(result.Failure.Message, "--volume-name-pattern") {
					t.Fatalf("missing name pattern: %v %s", err, out)
				}
				if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 2 {
					t.Fatalf("missing name pattern exit: %v", err)
				}
				fixture.mu.Lock()
				defer fixture.mu.Unlock()
				if fixture.calls != 0 {
					t.Fatalf("missing name pattern made %d fixture calls, want 0", fixture.calls)
				}
			})
		}
		out, err := exec.CommandContext(t.Context(), binary, "schema", "volume-template.create", "-o", "json").Output()
		var schema struct {
			Data struct {
				RequestSchema struct {
					Properties map[string]json.RawMessage
					Required   []string
				}
			}
		}
		if err != nil || json.Unmarshal(out, &schema) != nil ||
			schema.Data.RequestSchema.Properties["VolumeNamePattern"] == nil ||
			!slices.Contains(schema.Data.RequestSchema.Required, "VolumeNamePattern") {
			t.Fatalf("VolumeNamePattern must be required in schema: %v %s", err, out)
		}
	})
	t.Run("unexpected-template-from-validation", func(t *testing.T) {
		testVolumeValidationProbeCleanup(t, binary, "volume-template", "VolumeTemplate", "volt")
	})
	t.Run("unexpected-volume-from-validation", func(t *testing.T) {
		testVolumeValidationProbeCleanup(t, binary, "volume", "Volume", "vol")
	})
	t.Run("channel-isolation", func(t *testing.T) {
		stable := filepath.Join(t.TempDir(), "agr-stable")
		build := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=false", "-o", stable, "./cmd/agr")
		build.Dir = root
		build.Env = append(os.Environ(), "GOFLAGS=")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build stable: %v\n%s", err, out)
		}
		for _, group := range []string{"volume", "volume-template"} {
			if out, err := exec.CommandContext(t.Context(), stable, group, "--help").CombinedOutput(); err == nil {
				t.Fatalf("stable exposes %s: %s", group, out)
			}
			if out, err := exec.CommandContext(t.Context(), binary, group, "--help").CombinedOutput(); err != nil {
				t.Fatalf("preview omits %s: %v %s", group, err, out)
			}
			out, err := exec.CommandContext(t.Context(), binary, group, "create", "--help").CombinedOutput()
			if err != nil || strings.Contains(strings.ToLower(string(out)), "source-volume-id") || !strings.Contains(string(out), "AgentCbs") {
				t.Fatalf("%s create help must expose AgentCbs and omit SourceVolumeId: %v %s", group, err, out)
			}
			out, err = exec.CommandContext(t.Context(), binary, "schema", group+".create", "-o", "json").CombinedOutput()
			if err != nil || !json.Valid(out) || !strings.Contains(string(out), `"AgentCbs`) || strings.Contains(string(out), "SourceVolumeId") {
				t.Fatalf("%s create schema must expose AgentCbs and omit SourceVolumeId: %v %s", group, err, out)
			}
			out, err = exec.CommandContext(t.Context(), binary, group, "create", "--generate-skeleton").CombinedOutput()
			if err != nil || !json.Valid(out) || !strings.Contains(string(out), `"AgentCbs"`) || strings.Contains(string(out), "SourceVolumeId") {
				t.Fatalf("%s create skeleton must expose AgentCbs and omit SourceVolumeId: %v %s", group, err, out)
			}
		}
		fixture := newVolumeFixture(t, "")
		server := httptest.NewTLSServer(fixture)
		defer server.Close()
		cmd := exec.CommandContext(t.Context(), binary, "volume", "create", "-o", "json", "--request",
			`{"VolumeName":"workspace","AccessMode":"ReadOnlyMany","StorageType":"Cfs","Storage":{"Cfs":{"FileSystemId":"cfs-fixture","Path":"data"}},"SourceVolumeId":"vol-fixture"}`)
		cmd.Env = volumeEnv(t, server.URL)
		out, err := cmd.CombinedOutput()
		var result volumeEnvelope
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 2 || json.Unmarshal(out, &result) != nil ||
			result.Failure == nil || result.Failure.Code != "INVALID_REQUEST_JSON" || !strings.Contains(result.Failure.Message, "SourceVolumeId: unknown field") {
			t.Fatalf("SourceVolumeId must be rejected as unknown: %v %s", err, out)
		}
		fixture.mu.Lock()
		calls := fixture.calls
		fixture.mu.Unlock()
		if calls != 0 {
			t.Fatalf("SourceVolumeId reached fixture: %d calls", calls)
		}
		for _, candidate := range []string{binary, stable} {
			out, err := exec.CommandContext(t.Context(), candidate, "tool", "create", "--generate-skeleton").CombinedOutput()
			if err != nil {
				t.Fatalf("skeleton: %v %s", err, out)
			}
			for _, reference := range []string{`"VolumeTemplateName"`, `"ReuseKey"`} {
				if !strings.Contains(string(out), reference) {
					t.Fatalf("canonical mount reference %s missing: %s", reference, out)
				}
			}
		}
	})
}

func testVolumeValidationProbeCleanup(t *testing.T, binary, group, resource, prefix string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix mock CLI executable")
	}
	// Bypass local validation only for the selected probe. The candidate
	// creates and cleans up real fixture state, while the wrapper can replace its envelope.
	const script = `#!/bin/sh
set -eu
case "$1 $2 $4" in
  'volume-template create '*'"StorageSpec":'*)
    request=${4%\}}',"VolumeNamePattern":"fixture-${reuse_key}"}'
    ;;
  'volume create '*'-val-vol-1"'*)
    request=${4%\}}',"AccessMode":"ReadWriteMany","StorageType":"Cfs","Storage":{"Cfs":{"FileSystemId":"cfs-fixture","Path":"probe"}}}'
    ;;
  "$PROBE_GROUP list "*|"$PROBE_GROUP delete "*)
    printf '%s %s\n' "$2" "$4" >> "$PROBE_DIR/cleanup.log"
    ;;
esac
if [ "$1" = "$PROBE_GROUP" ] && [ -n "${request:-}" ]; then
  printf '%s\n' "$4" > "$PROBE_DIR/create.json"
  if [ "$PROBE_SKIP_CREATE" = false ]; then
    created=$("$REAL_AGR" "$1" "$2" "$3" "$request" "$5" "$6")
  fi
  printf '%s\n' "${PROBE_RESPONSE:-$created}"
  exit "$PROBE_EXIT"
fi
exec "$REAL_AGR" "$@"
`
	probeID, existingID := prefix+"-probe", prefix+"-existing"
	idField, idsField, namesField := resource+"Id", resource+"Ids", resource+"Names"
	const requestIDOnly = `{"Status":"succeeded","Data":{"RequestId":"fixture"}}`
	const rejectedRequestIDOnly = `{"Status":"failed","Failure":{"Code":"InvalidParameter","Kind":"runtime","Details":{"RequestId":"fixture"}}}`
	partialFailure := func(id string) string {
		return fmt.Sprintf(`{"Status":"failed","Failure":{"Code":"PartialFailure","Kind":"runtime","Details":{"ResourceId":%q}}}`, id)
	}
	for _, tc := range []struct {
		name, response, returnedID, deleteError string
		exit, probeListDelay                    int
		skipCreate, unconfirmed                 bool
	}{
		{name: "nested-id", returnedID: probeID},
		{name: "nested-id-delayed", returnedID: probeID, probeListDelay: 3},
		{name: "top-level-id", returnedID: probeID, response: fmt.Sprintf(`{"Status":"succeeded","Data":{%q:%q}}`, idField, probeID)},
		{name: "request-id", response: requestIDOnly},
		{name: "request-id-delayed", response: requestIDOnly, probeListDelay: 3},
		{name: "request-id-late", response: requestIDOnly, probeListDelay: 6},
		{name: "partial-failure-owned-id", returnedID: probeID, response: partialFailure(probeID), exit: 1},
		{name: "partial-failure-owned-id-delayed", returnedID: probeID, response: partialFailure(probeID), exit: 1, probeListDelay: 3},
		{name: "partial-failure-foreign-id", returnedID: existingID, response: partialFailure(existingID), exit: 1},
		{name: "partial-failure-foreign-id-delayed", returnedID: existingID, response: partialFailure(existingID), exit: 1, probeListDelay: 6},
		{name: "partial-failure-foreign-id-without-probe", returnedID: existingID, response: partialFailure(existingID), exit: 1, skipCreate: true, unconfirmed: true},
		{name: "rejected-request-id", response: rejectedRequestIDOnly, exit: 1, skipCreate: true, unconfirmed: true},
		{name: "rejected-request-id-delayed", response: rejectedRequestIDOnly, exit: 1, probeListDelay: 6},
		{name: "request-id-without-resource", response: requestIDOnly, skipCreate: true, unconfirmed: true},
		{name: "partial-failure-unconfirmed-id", returnedID: probeID, response: partialFailure(probeID), exit: 1, skipCreate: true, unconfirmed: true},
		{name: "owned-id-retries-busy-delete", returnedID: probeID, deleteError: "ResourceUnavailable"},
		{name: "request-id-retries-busy-delete", response: requestIDOnly, deleteError: "ResourceUnavailable.StateChanged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			volumeStorageEnv(t)
			wantCleanup := "pass"
			if tc.unconfirmed {
				wantCleanup = "fail"
				volumeProbeLookupTimeout = 300 * time.Millisecond
				t.Cleanup(func() { volumeProbeLookupTimeout = 0 })
			}
			fixture := newVolumeFixture(t, "")
			fixture.validationProbeID = probeID
			fixture.probeDeleteError = tc.deleteError
			fixture.probeListDelay = tc.probeListDelay
			store := fixture.volumes
			existingName := "existing-vol"
			if resource == "VolumeTemplate" {
				store = fixture.templates
				existingName = "existing-tpl"
			}
			delete(store, prefix+"-preexisting")
			store[existingID] = map[string]any{idField: existingID, resource + "Name": existingName, "Status": "ACTIVE"}
			server := httptest.NewTLSServer(fixture)
			defer server.Close()
			dir := t.TempDir()
			wrapper := filepath.Join(dir, "agr-validation-probe")
			if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			env := append(volumeEnv(t, server.URL), "REAL_AGR="+binary, "PROBE_DIR="+dir,
				"PROBE_GROUP="+group, "PROBE_RESPONSE="+tc.response, fmt.Sprintf("PROBE_EXIT=%d", tc.exit), fmt.Sprintf("PROBE_SKIP_CREATE=%t", tc.skipCreate))
			plan := patchcoverage.Plan{Bindings: []patchcoverage.Binding{
				{Scenario: "volume.lifecycle", Assertions: volumeAssertions},
			}}
			results, err := patchtest.Run(t.Context(), plan, Registry, wrapper, env)
			if err == nil || len(results) != 1 || results[0].Status != "fail" || results[0].Cleanup != wantCleanup {
				t.Fatalf("unexpected create: results=%+v err=%v", results, err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "create.json"))
			if err != nil {
				t.Fatal(err)
			}
			var request map[string]any
			if err := json.Unmarshal(raw, &request); err != nil {
				t.Fatal(err)
			}
			name := volumeString(request, resource+"Name")
			if !strings.HasPrefix(name, "agr-volume-e2e-") {
				t.Fatalf("invalid probe name: %s", raw)
			}
			if resource == "VolumeTemplate" {
				path := volumeString(volumeNested(request, "StorageSpec", "Cfs"), "PathPattern")
				if !strings.HasSuffix(name, "-val-tpl-2") || request["VolumeNamePattern"] != nil || path != "agr-e2e/"+name+"/${reuse_key}" {
					t.Fatalf("invalid template probe: %s", raw)
				}
			} else if !strings.HasSuffix(name, "-val-vol-1") || request["AccessMode"] != nil {
				t.Fatalf("invalid volume probe: %s", raw)
			}
			deleteCall := fmt.Sprintf("delete {%q:%q}\n", idField, probeID)
			if tc.deleteError != "" {
				deleteCall += deleteCall
			}
			listByName := fmt.Sprintf("list {%q:[%q]}\n", namesField, name)
			listByID := fmt.Sprintf("list {%q:[%q]}\n", idsField, tc.returnedID)
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if volumeString(store[existingID], resource+"Name") != existingName || store[probeID] != nil || len(store) != 1 {
				t.Fatalf("fixture should retain only %s: %v", existingID, store)
			}
			calls, err := os.ReadFile(filepath.Join(dir, "cleanup.log"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.unconfirmed {
				// The number of calls before the deadline depends on subprocess timing.
				firstLookup := listByName
				if tc.returnedID != "" {
					firstLookup = listByID
				}
				if !strings.HasPrefix(string(calls), firstLookup) || strings.Contains(string(calls), "delete ") {
					t.Fatalf("cleanup must look for the probe before timing out: %q", calls)
				}
				return
			}
			want := listByName + deleteCall + listByName
			switch {
			case tc.returnedID == probeID && tc.probeListDelay == 3:
				want = listByID + listByName + listByID + want
			case tc.returnedID == probeID:
				want = listByID + deleteCall + listByName + listByName + listByID
			default:
				want = strings.Repeat(listByName, tc.probeListDelay) + want
				if tc.returnedID != "" {
					want = listByID + want
				}
			}
			if string(calls) != want {
				t.Fatalf("cleanup calls=%q want=%q", calls, want)
			}
		})
	}
}

var volumeStorageVars = []string{
	"AGR_VOLUME_COS_ENDPOINT", "AGR_VOLUME_COS_BUCKET", "AGR_VOLUME_CFS_FILESYSTEM_ID",
	"AGR_VOLUME_STORAGE_ROLE_ARN", "AGR_VOLUME_TOOL_TYPE", "AGR_VOLUME_TOOL_ROLE_ARN",
}

// volumeStorageEnv configures the scenario process, not the candidate CLI: the
// storage identifiers are read by the runner before any command is invoked.
func volumeStorageEnv(t *testing.T) {
	t.Helper()
	for name, value := range map[string]string{
		"AGR_VOLUME_COS_ENDPOINT":      "fixture.cos.ap-guangzhou.myqcloud.com",
		"AGR_VOLUME_COS_BUCKET":        "fixture-bucket",
		"AGR_VOLUME_CFS_FILESYSTEM_ID": "cfs-fixture",
		"AGR_VOLUME_STORAGE_ROLE_ARN":  "qcs::cam::uin/100000000001:roleName/AGSFixtureStorageRole",
		"AGR_VOLUME_TOOL_TYPE":         "browser",
		"AGR_VOLUME_TOOL_ROLE_ARN":     "qcs::cam::uin/100000000001:roleName/AGSFixtureRole",
	} {
		t.Setenv(name, value)
	}
}

func volumeEnv(t *testing.T, serverURL string) []string {
	t.Helper()
	return []string{
		"HOME=" + t.TempDir(),
		"PATH=" + os.Getenv("PATH"),
		"TENCENTCLOUD_SECRET_ID=fake",
		"TENCENTCLOUD_SECRET_KEY=fake",
		"TENCENTCLOUD_TOKEN=fake-session",
		"AGR_REGION=ap-guangzhou",
		"AGR_CLOUD_ENDPOINT=" + strings.TrimPrefix(serverURL, "https://"),
		"AGR_INSECURE_SKIP_VERIFY=1",
	}
}

type volumeFixture struct {
	t         *testing.T
	mu        sync.Mutex
	fault     string
	calls     int
	sequence  int
	volumes   map[string]map[string]any
	templates map[string]map[string]any
	tools     map[string]map[string]any
	tokens    map[string]string

	asyncTags             bool
	creatingVolumeLists   int
	creatingTemplateLists int
	validationProbeID     string
	probeDeleteError      string
	probeListDelay        int
}

func newVolumeFixture(t *testing.T, fault string) *volumeFixture {
	fixture := &volumeFixture{
		t:         t,
		fault:     fault,
		volumes:   map[string]map[string]any{},
		templates: map[string]map[string]any{},
		tools:     map[string]map[string]any{},
		tokens:    map[string]string{},
	}
	// Account resources the scenario does not own must not satisfy any filter
	// or pagination assertion.
	fixture.volumes["vol-preexisting"] = map[string]any{
		"VolumeId": "vol-preexisting", "VolumeName": "preexisting", "Status": "ACTIVE",
		"AccessMode": "ReadWriteOnce", "StorageType": "Cos",
	}
	fixture.templates["volt-preexisting"] = map[string]any{
		"VolumeTemplateId": "volt-preexisting", "VolumeTemplateName": "preexisting", "Status": "ACTIVE",
		"AccessMode": "ReadWriteOnce", "StorageType": "Cos",
	}
	return fixture
}

func (f *volumeFixture) nextID(prefix string) string {
	f.sequence++
	return fmt.Sprintf("%s-fixture%d", prefix, f.sequence)
}

func (f *volumeFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if r.Header.Get("Authorization") == "" || r.Header.Get("X-TC-Token") != "fake-session" {
		f.t.Error("missing signed temporary credentials")
	}
	var req map[string]any
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.t.Error(err)
		return
	}
	response := map[string]any{"RequestId": "fixture"}
	notFound := func() {
		response["Error"] = map[string]any{"Code": "ResourceNotFound.VolumeNotExist", "Message": "missing fixture"}
	}
	switch r.Header.Get("X-TC-Action") {
	case "CreateVolume":
		response["Volume"] = f.create(req, "vol", "VolumeId", "VolumeName", "Storage", f.volumes)
	case "DescribeVolumeList":
		set, total := f.list(req, f.volumes, "VolumeId", "VolumeName", "VolumeIds", "VolumeNames", "volume-name", "volume")
		f.creatingVolumeLists += finishFixtureTagSync(set)
		response["VolumeSet"], response["TotalCount"] = set, total
		if f.fault == "malformed-volume-set" && total == 0 {
			response["VolumeSet"] = map[string]any{}
		}
	case "UpdateVolume":
		stored := f.find(req, f.volumes, "VolumeId", "VolumeName")
		if stored == nil {
			notFound()
			break
		}
		if f.fault != "drop-volume-tags" && !f.ignoresIDSelector(req, "VolumeId") {
			f.copyUpdate(stored, req)
		}
	case "DeleteVolume":
		f.remove(req, response, f.volumes, "VolumeId", "VolumeName")
	case "CreateVolumeTemplate":
		if !strings.Contains(volumeString(req, "VolumeNamePattern"), "${reuse_key}") {
			response["Error"] = map[string]any{"Code": "InvalidParameter", "Message": "VolumeNamePattern must contain ${reuse_key}"}
		} else {
			response["VolumeTemplate"] = f.create(req, "volt", "VolumeTemplateId", "VolumeTemplateName", "StorageSpec", f.templates)
		}
	case "DescribeVolumeTemplateList":
		set, total := f.list(req, f.templates, "VolumeTemplateId", "VolumeTemplateName", "VolumeTemplateIds", "VolumeTemplateNames", "volume-template-name", "template")
		f.creatingTemplateLists += finishFixtureTagSync(set)
		response["VolumeTemplateSet"], response["TotalCount"] = set, total
		if f.fault == "malformed-template-set" && total == 0 {
			response["VolumeTemplateSet"] = "invalid"
		}
	case "UpdateVolumeTemplate":
		stored := f.find(req, f.templates, "VolumeTemplateId", "VolumeTemplateName")
		if stored == nil {
			notFound()
			break
		}
		if f.fault != "drop-template-update" && !f.ignoresIDSelector(req, "VolumeTemplateId") {
			f.copyUpdate(stored, req)
		}
	case "DeleteVolumeTemplate":
		f.remove(req, response, f.templates, "VolumeTemplateId", "VolumeTemplateName")
	case "CreateSandboxTool":
		id := f.nextID("tool")
		tool := maps.Clone(req)
		tool["ToolId"], tool["Status"] = id, "ACTIVE"
		tool["StorageMounts"] = f.mounts(req["StorageMounts"])
		f.tools[id] = tool
		response["ToolId"] = id
	case "DescribeSandboxToolList":
		var set []any
		for _, id := range fixtureStrings(req["ToolIds"]) {
			if tool, ok := f.tools[id]; ok {
				set = append(set, tool)
			}
		}
		response["SandboxToolSet"], response["TotalCount"] = set, len(set)
	case "DeleteSandboxTool":
		id, _ := req["ToolId"].(string)
		delete(f.tools, id)
	default:
		f.t.Errorf("unexpected action %q", r.Header.Get("X-TC-Action"))
	}
	if err := json.NewEncoder(w).Encode(map[string]any{"Response": response}); err != nil {
		f.t.Error(err)
	}
}

// create models client-token idempotency and the stored resource projection.
func (f *volumeFixture) create(req map[string]any, prefix, idField, nameField, storageField string, store map[string]map[string]any) map[string]any {
	if token, ok := req["ClientToken"].(string); ok && token != "" && f.fault != "ignore-client-token" {
		if id, seen := f.tokens[token]; seen {
			return store[id]
		}
	}
	id := f.validationProbeID
	if id == "" {
		id = f.nextID(prefix)
	}
	created := maps.Clone(req)
	delete(created, "ClientToken")
	created[idField], created["Status"] = id, "ACTIVE"
	created["CreatedAt"], created["UpdatedAt"] = "2026-09-18T00:00:00Z", "2026-09-18T00:00:00Z"
	if f.asyncTags {
		created["Status"] = "CREATING"
	}
	if idField == "VolumeId" {
		// A standalone volume keeps its storage until it is deleted explicitly.
		created["ReclaimPolicy"] = "Retain"
	}
	switch f.fault {
	case "drop-volume-storage":
		if storageField == "Storage" {
			delete(created, storageField)
		}
	case "drop-template-spec":
		if storageField == "StorageSpec" {
			delete(created, storageField)
		}
	case "drop-template-link":
		// A standalone volume must never report a template linkage.
		if idField == "VolumeId" {
			created["VolumeTemplateId"], created["ReuseKey"] = "volt-bogus", "bogus"
		}
	case "drop-storage-role":
		delete(created, "StorageRoleArn")
	case "drop-timestamps":
		delete(created, "CreatedAt")
		delete(created, "UpdatedAt")
	case "drop-reclaim-policy":
		if idField == "VolumeId" {
			delete(created, "ReclaimPolicy")
		}
	case "report-mounted-instance":
		if idField == "VolumeId" {
			created["MountedInstanceId"] = "rd2xjhpjrs7qqdbg37dwxu7nfdqltvbo"
		}
	}
	store[id] = created
	if token, ok := req["ClientToken"].(string); ok && token != "" {
		f.tokens[token] = id
	}
	return created
}

// finishFixtureTagSync models a read before the asynchronous tag sync completes.
func finishFixtureTagSync(set []any) int {
	creating := 0
	for i, item := range set {
		stored := volumeObject(item)
		if stored["Status"] != "CREATING" {
			continue
		}
		pending := maps.Clone(stored)
		pending["Tags"] = []any{}
		set[i] = pending
		stored["Status"] = "ACTIVE"
		creating++
	}
	return creating
}

// ignoresIDSelector drops updates addressed by ID, leaving the name selector
// working, so only the by-ID assertions can notice.
func (f *volumeFixture) ignoresIDSelector(req map[string]any, idField string) bool {
	id, _ := req[idField].(string)
	return f.fault == "ignore-update-id" && id != ""
}

func (f *volumeFixture) copyUpdate(stored, req map[string]any) {
	if tags, ok := req["Tags"].([]any); f.fault == "ignore-empty-tags" && ok && len(tags) == 0 {
		req = maps.Clone(req)
		delete(req, "Tags")
	}
	maps.Copy(stored, req)
}

func (f *volumeFixture) find(req map[string]any, store map[string]map[string]any, idField, nameField string) map[string]any {
	if id, ok := req[idField].(string); ok && id != "" {
		return store[id]
	}
	name, _ := req[nameField].(string)
	for _, stored := range store {
		if stored[nameField] == name {
			return stored
		}
	}
	return nil
}

func (f *volumeFixture) remove(req, response map[string]any, store map[string]map[string]any, idField, nameField string) {
	if f.fault == "retain-resource" {
		return
	}
	stored := f.find(req, store, idField, nameField)
	if stored == nil {
		return
	}
	id, _ := stored[idField].(string)
	if id == f.validationProbeID && f.probeDeleteError != "" {
		response["Error"] = map[string]any{"Code": f.probeDeleteError, "Message": "resource is busy"}
		f.probeDeleteError = ""
		return
	}
	delete(store, id)
}

// list applies the documented filter and pagination semantics; each fault turns
// exactly one of them into a no-op.
func (f *volumeFixture) list(req map[string]any, store map[string]map[string]any, idField, nameField, idsField, namesField, nameFilter, kind string) ([]any, int) {
	rows := []any{}
	for _, stored := range fixtureSorted(store, idField) {
		if ids := fixtureStrings(req[idsField]); len(ids) > 0 && f.fault != "ignore-"+kind+"-ids" {
			if !fixtureContains(ids, stored[idField]) {
				continue
			}
		}
		if names := fixtureStrings(req[namesField]); len(names) > 0 && f.fault != "ignore-"+kind+"-names" {
			if !fixtureContains(names, stored[nameField]) {
				continue
			}
		}
		if filters, ok := req["Filters"].([]any); ok && f.fault != "ignore-"+kind+"-filters" {
			matched := true
			for _, raw := range filters {
				filter, _ := raw.(map[string]any)
				values := fixtureStrings(filter["Values"])
				switch filter["Name"] {
				case nameFilter:
					if !fixtureContains(values, stored[nameField]) {
						matched = false
					}
				case "tag-key":
					if !fixtureTagKey(stored["Tags"], values) {
						matched = false
					}
				default:
					f.t.Errorf("unexpected filter %v", filter["Name"])
				}
			}
			if !matched {
				continue
			}
		}
		if f.probeListDelay > 0 && volumeString(stored, idField) == f.validationProbeID {
			f.probeListDelay--
			continue
		}
		rows = append(rows, stored)
	}
	total := len(rows)
	if offset, ok := req["Offset"].(float64); ok && f.fault != "ignore-"+kind+"-offset" {
		rows = rows[min(int(offset), len(rows)):]
	}
	if limit, ok := req["Limit"].(float64); ok && limit > 0 && f.fault != "ignore-"+kind+"-limit" {
		rows = rows[:min(int(limit), len(rows))]
	}
	return rows, total
}

// mounts models the wire projection of the patched StorageMount members.
func (f *volumeFixture) mounts(value any) []any {
	items, _ := value.([]any)
	out := make([]any, 0, len(items))
	for _, item := range items {
		mount := maps.Clone(volumeObject(item))
		out = append(out, mount)
	}
	return out
}

func fixtureSorted(store map[string]map[string]any, idField string) []map[string]any {
	ids := make([]string, 0, len(store))
	for id := range store {
		ids = append(ids, id)
	}
	// Stable order keeps one-per-page assertions deterministic.
	slices.Sort(ids)
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		out = append(out, store[id])
	}
	return out
}

func fixtureStrings(value any) []string {
	items, _ := value.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

func fixtureTagKey(tags any, keys []string) bool {
	rows, _ := tags.([]any)
	for _, row := range rows {
		tag, _ := row.(map[string]any)
		if fixtureContains(keys, tag["Key"]) {
			return true
		}
	}
	return false
}

func fixtureContains(values []string, candidate any) bool {
	text, _ := candidate.(string)
	for _, value := range values {
		if value == text {
			return true
		}
	}
	return false
}
