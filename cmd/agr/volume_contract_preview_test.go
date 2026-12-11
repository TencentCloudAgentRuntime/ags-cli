//go:build preview

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestPreviewVolumeCommands(t *testing.T) {
	for _, tc := range []struct{ id, field, flag, fieldType, flagType string }{
		{"volume.create", "Storage", "storage", "object", "json"},
		{"volume.list", "Offset", "offset", "integer", "integer"},
		{"volume.update", "Tags", "tags", "array", "json"},
		{"volume.delete", "VolumeId", "volume-id", "string", "string"},
		{"volume-template.create", "StorageSpec", "storage-spec", "object", "json"},
		{"volume-template.list", "Offset", "offset", "integer", "integer"},
		{"volume-template.update", "Tags", "tags", "array", "json"},
		{"volume-template.delete", "VolumeTemplateId", "volume-template-id", "string", "string"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			cmd, ok := findCobraCommand(contractRoot(), tc.id)
			if !ok {
				t.Fatalf("preview command %s missing", tc.id)
			}
			help := commandHelp(t, cmd)
			if !strings.Contains(help, "Available in preview builds.") ||
				!strings.Contains(help, "--"+tc.flag) || !strings.Contains(help, "agr "+strings.ReplaceAll(tc.id, ".", " ")) {
				t.Fatalf("help missing preview status, flag, or example: %s", help)
			}
			schema := schemaForCommand(t, tc.id)
			property := schema.RequestSchema[tc.field]
			if !schema.SupportsRequest || property.Type != tc.fieldType || property.CliFlag == nil ||
				*property.CliFlag != tc.flag || schema.Flags[tc.flag].Type != tc.flagType {
				t.Fatalf("unexpected command schema: %+v", schema)
			}
			if tc.flag == "storage" || tc.flag == "storage-spec" {
				if !strings.Contains(schema.Flags[tc.flag].Format, `{"AgentCbs":{"Capacity":"20Gi"}}`) {
					t.Fatalf("schema storage format omits AgentCbs: %q", schema.Flags[tc.flag].Format)
				}
				storageType := schema.Flags["storage-type"]
				if !strings.Contains(help, "--storage-type AgentCbs") || strings.Contains(help, "--storage-type AgentCBS") ||
					!slices.Equal(storageType.Values, []string{"Cos", "Cfs", "AgentCbs"}) ||
					!strings.Contains(storageType.Description, "Cos, Cfs, or AgentCbs") || strings.Contains(storageType.Description, "AgentCBS") ||
					!slices.ContainsFunc(schema.Examples, func(example string) bool { return strings.Contains(example, "--storage-type AgentCbs") }) ||
					slices.ContainsFunc(schema.Examples, func(example string) bool { return strings.Contains(example, "--storage-type AgentCBS") }) {
					t.Fatalf("help and schema must use case-sensitive storage types: %+v", storageType)
				}
			}
		})
	}
}

func TestPreviewVolumeTemplateRequiresNamePattern(t *testing.T) {
	out, err := runAGR(t, "schema", "volume-template.create", "-o", "json")
	var envelope struct{ Data cli.CommandSchema }
	if err != nil || json.Unmarshal([]byte(out), &envelope) != nil || envelope.Data.RequestSchema == nil ||
		!slices.Contains(envelope.Data.RequestSchema.Required, "VolumeNamePattern") {
		t.Fatalf("VolumeNamePattern must be required: %v %s", err, out)
	}
	cmd, ok := findCobraCommand(contractRoot(), "volume-template.create")
	if !ok {
		t.Fatal("preview volume-template create command missing")
	}
	help := commandHelp(t, cmd)
	for _, want := range []string{"--volume-name-pattern", "exactly one ${reuse_key}", "256 characters", "128 characters"} {
		if !strings.Contains(help, want) {
			t.Errorf("help omits %q: %s", want, help)
		}
	}
}

func TestPreviewVolumeTemplateRejectsInvalidNamePattern(t *testing.T) {
	const fields = `"VolumeTemplateName":"disk","AccessMode":"ReadWriteOnce","ReclaimPolicy":"Retain","StorageType":"AgentCbs","StorageSpec":{"AgentCbs":{"Capacity":"20Gi"}}`
	flags := []string{"--volume-template-name", "disk", "--access-mode", "ReadWriteOnce", "--reclaim-policy", "Retain",
		"--storage-type", "AgentCbs", "--storage-spec", `{"AgentCbs":{"Capacity":"20Gi"}}`}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected API call %s", r.Header.Get("X-TC-Action"))
		_, _ = w.Write([]byte(`{"Response":{"RequestId":"unexpected"}}`))
	}))
	defer server.Close()

	for _, tc := range []struct {
		name, code string
		args       []string
	}{
		{"missing flag", "MISSING_REQUIRED_FLAG", flags},
		{"missing JSON member", "MISSING_REQUIRED_FLAG", []string{"--request", "{" + fields + "}"}},
		{"no placeholder flag", "INVALID_REQUEST_JSON", append(slices.Clone(flags), "--volume-name-pattern", "disk")},
		{"two placeholders flag", "INVALID_REQUEST_JSON", append(slices.Clone(flags), "--volume-name-pattern", "${reuse_key}-${reuse_key}")},
		{"no placeholder JSON", "INVALID_REQUEST_JSON", []string{"--request", "{" + fields + `,"VolumeNamePattern":"disk"}`}},
		{"two placeholders JSON", "INVALID_REQUEST_JSON", []string{"--request", "{" + fields + `,"VolumeNamePattern":"${reuse_key}-${reuse_key}"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, stderr, err := runSnapshotCLI(t, server, "", append([]string{"volume-template", "create"}, tc.args...)...)
			var envelope output.Envelope
			if exitCodeOf(err) != output.ExitUsage || json.Unmarshal(out, &envelope) != nil || envelope.Failure == nil ||
				envelope.Failure.Code != tc.code || envelope.Failure.Kind != output.KindUsage {
				t.Fatalf("want %s with exit 2, got %v\nstdout=%s\nstderr=%s", tc.code, err, out, stderr)
			}
			if tc.code == "INVALID_REQUEST_JSON" && !strings.Contains(envelope.Failure.Message, "exactly one ${reuse_key}") {
				t.Errorf("missing name pattern constraint in %q", envelope.Failure.Message)
			}
		})
	}
}

func TestPreviewVolumeAgentCbsConstraints(t *testing.T) {
	for _, tc := range []struct {
		group        string
		restrictions map[string]string
	}{
		{"volume", map[string]string{
			"access-mode": "AgentCbs supports only ReadWriteOnce.",
		}},
		{"volume-template", map[string]string{
			"access-mode":      "AgentCbs supports only ReadWriteOnce.",
			"reclaim-policy":   "AgentCbs supports only Retain.",
			"storage-role-arn": "Omit --storage-role-arn for AgentCbs.",
		}},
	} {
		t.Run(tc.group, func(t *testing.T) {
			help, err := runAGR(t, tc.group, "create", "--help")
			if err != nil {
				t.Fatalf("help: %v\n%s", err, help)
			}
			help = strings.Join(strings.Fields(help), " ")
			schema := schemaForCommand(t, tc.group+".create")
			for flag, want := range tc.restrictions {
				if !strings.Contains(help, want) {
					t.Errorf("help for --%s omits %q", flag, want)
				}
				if description := schema.Flags[flag].Description; !strings.Contains(description, want) {
					t.Errorf("schema for --%s omits %q: %q", flag, want, description)
				}
			}
		})
	}
}

func TestPreviewVolumeCreateStorage(t *testing.T) {
	const volume = `{"Volume":{"VolumeId":"vol-test"},"RequestId":"req-test"}`
	const template = `{"VolumeTemplate":{"VolumeTemplateId":"volt-test"},"RequestId":"req-test"}`
	const pattern = "${reuse_key}"
	for _, tc := range []struct {
		backend, storage, spec string
	}{
		{"Cos", `{"Cos":{"Endpoint":"cos.example.test","BucketName":"fixture","BucketPath":"data"}}`,
			`{"Cos":{"Endpoint":"cos.example.test","BucketName":"fixture","BucketPathPattern":"data/${reuse_key}"}}`},
		{"Cfs", `{"Cfs":{"FileSystemId":"cfs-test","Path":"data"}}`, `{"Cfs":{"FileSystemId":"cfs-test","PathPattern":"data/${reuse_key}"}}`},
		{"AgentCbs", `{"AgentCbs":{"Capacity":"20Gi"}}`, `{"AgentCbs":{"Capacity":"20Gi"}}`},
	} {
		t.Run(tc.backend+"/volume", func(t *testing.T) {
			request := `{"VolumeName":"disk","AccessMode":"ReadWriteOnce","StorageType":"` + tc.backend + `","Storage":` + tc.storage + `}`
			out := runAGSContractFixture(t, "CreateVolume", request, volume, "json", "volume", "create",
				"--volume-name", "disk", "--access-mode", "ReadWriteOnce", "--storage-type", tc.backend, "--storage", tc.storage)
			data := syncedContractData(t, out)
			var resource struct{ VolumeId string }
			if string(data["RequestId"]) != `"req-test"` || json.Unmarshal(data["Volume"], &resource) != nil || resource.VolumeId != "vol-test" {
				t.Fatalf("create result lost volume or request ID: %s", out)
			}
		})
		t.Run(tc.backend+"/template", func(t *testing.T) {
			request := `{"VolumeTemplateName":"disk","AccessMode":"ReadWriteOnce","ReclaimPolicy":"Retain","StorageType":"` + tc.backend +
				`","StorageSpec":` + tc.spec + `,"VolumeNamePattern":"` + pattern + `"}`
			out := runAGSContractFixture(t, "CreateVolumeTemplate", request, template, "json", "volume-template", "create",
				"--volume-template-name", "disk", "--access-mode", "ReadWriteOnce", "--reclaim-policy", "Retain",
				"--storage-type", tc.backend, "--storage-spec", tc.spec, "--volume-name-pattern", pattern)
			data := syncedContractData(t, out)
			var resource struct{ VolumeTemplateId string }
			if string(data["RequestId"]) != `"req-test"` || json.Unmarshal(data["VolumeTemplate"], &resource) != nil || resource.VolumeTemplateId != "volt-test" {
				t.Fatalf("create result lost template or request ID: %s", out)
			}
		})
	}
}

func TestPreviewVolumeMutationSelectors(t *testing.T) {
	for _, resource := range []struct {
		group, action, id, name, idFlag, nameFlag string
	}{
		{"volume", "Volume", "VolumeId", "VolumeName", "--volume-id", "--volume-name"},
		{"volume-template", "VolumeTemplate", "VolumeTemplateId", "VolumeTemplateName", "--volume-template-id", "--volume-template-name"},
	} {
		for _, selector := range []struct{ field, flag, value string }{
			{resource.id, resource.idFlag, "resource-id"},
			{resource.name, resource.nameFlag, "resource-name"},
		} {
			t.Run(resource.group+"/update/"+selector.field, func(t *testing.T) {
				request := `{"` + selector.field + `":"` + selector.value + `","Tags":[]}`
				runAGSContractFixture(t, "Update"+resource.action, request, `{"RequestId":"req-test"}`, "json",
					resource.group, "update", selector.flag, selector.value, "--tags", "[]")
			})
			t.Run(resource.group+"/delete/"+selector.field, func(t *testing.T) {
				request := `{"` + selector.field + `":"` + selector.value + `"}`
				runAGSContractFixture(t, "Delete"+resource.action, request, `{"RequestId":"req-test"}`, "json",
					resource.group, "delete", selector.flag, selector.value)
			})
		}
	}
}

func TestPreviewVolumeCreateText(t *testing.T) {
	for _, tc := range []struct{ group, action, request, response string }{
		{"volume", "CreateVolume",
			`{"VolumeName":"disk","AccessMode":"ReadWriteMany","StorageType":"Cfs","Storage":{"Cfs":{"FileSystemId":"cfs-test","Path":"data"}}}`,
			`{"Volume":{"VolumeId":"vol-test","Storage":null},"RequestId":"req-test"}`},
		{"volume-template", "CreateVolumeTemplate",
			`{"VolumeTemplateName":"disk","AccessMode":"ReadOnlyMany","ReclaimPolicy":"Retain","StorageType":"Cfs","StorageSpec":{"Cfs":{"FileSystemId":"cfs-test","PathPattern":"data/${reuse_key}"}},"VolumeNamePattern":"${reuse_key}"}`,
			`{"VolumeTemplate":{"VolumeTemplateId":"volt-test","StorageSpec":null},"RequestId":"req-test"}`},
	} {
		t.Run(tc.group, func(t *testing.T) {
			out := runAGSContractFixture(t, tc.action, tc.request, tc.response, "text", tc.group, "create", "--request", tc.request)
			var got, want map[string]any
			if err := json.Unmarshal([]byte(tc.response), &want); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(out, &got); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("response fields lost: err=%v got=%s want=%s", err, out, tc.response)
			}
		})
	}
}

func TestPreviewVolumeListPagingAndNullFields(t *testing.T) {
	const timestamps = `"CreatedAt":"2026-12-04T08:01:35+08:00","UpdatedAt":"2026-12-04T08:30:00+08:00"`
	for _, tc := range []struct{ group, action, response string }{
		{"volume", "DescribeVolumeList", `{"VolumeSet":[{"VolumeId":"vol-test","Storage":null,"Tags":null,"VolumeTemplateId":null,"ReuseKey":null,"MountedInstanceId":null,"Capacity":null,"StorageRoleArn":null,` + timestamps + `}],"TotalCount":1,"RequestId":"req-test"}`},
		{"volume-template", "DescribeVolumeTemplateList", `{"VolumeTemplateSet":[{"VolumeTemplateId":"volt-test","StorageSpec":null,"Tags":null,"DefaultCapacity":null,"VolumeNamePattern":null,"StorageRoleArn":null,` + timestamps + `}],"TotalCount":1,"RequestId":"req-test"}`},
	} {
		for _, format := range []string{"json", "text"} {
			t.Run(tc.group+"/"+format, func(t *testing.T) {
				out := runAGSContractFixture(t, tc.action, `{"Offset":0,"Limit":20}`, tc.response, format,
					tc.group, "list", "--offset", "0", "--limit", "20")
				if format == "json" {
					data := syncedContractData(t, out)
					var err error
					out, err = json.Marshal(data)
					if err != nil {
						t.Fatal(err)
					}
				}
				var got, want map[string]any
				if err := json.Unmarshal([]byte(tc.response), &want); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(out, &got); err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("response fields lost: err=%v got=%s want=%s", err, out, tc.response)
				}
			})
		}
	}
}
