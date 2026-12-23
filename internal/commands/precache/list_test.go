package precache

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

type fakeListControlPlane struct {
	action   string
	request  map[string]any
	response any
	err      error
}

func (f *fakeListControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action, f.request = action, request
	if f.err != nil {
		return nil, f.err
	}
	return apivalue.Decode(f.response)
}

func TestListRequestAndPresentationPreserveWireData(t *testing.T) {
	response := map[string]any{
		"PreCacheImageList": []any{
			map[string]any{"PreCacheImageId": "cache-ready", "Image": "example:latest", "Status": "Success", "ReadyTime": "2026-11-09T22:54:47+08:00", "Future": json.Number("9007199254740993")},
			map[string]any{"PreCacheImageId": "cache-pending", "Image": "other:latest", "Status": "Pending"},
		},
		"NextToken": "next-cursor", "TotalCount": json.Number("9007199254740993"),
	}
	cp := &fakeListControlPlane{response: response}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"filters":          {Name: "filters", Type: command.FlagString, String: `[{"Name":"status","Values":["Success"]}]`, Changed: true},
		"max-results":      {Name: "max-results", Type: command.FlagInt, Int: 20, Changed: true},
		"next-token":       {Name: "next-token", Type: command.FlagString, String: "previous-cursor", Changed: true},
		"need-total-count": {Name: "need-total-count", Type: command.FlagBool, Bool: false, Changed: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"Filters": []any{map[string]any{"Name": "status", "Values": []any{"Success"}}}, "MaxResults": 20, "NextToken": "previous-cursor", "NeedTotalCount": false}
	if cp.action != "DescribePreCacheImageList" || !reflect.DeepEqual(cp.request, want) {
		t.Fatalf("action=%s request=%v", cp.action, cp.request)
	}
	if !reflect.DeepEqual(result.Data, apivalue.Object(response)) {
		t.Fatalf("wire data changed: %v", result.Data)
	}
	var text bytes.Buffer
	result.Text(&text)
	for _, value := range []string{"READY TIME", "cache-ready", "cache-pending", "2026-11-09T22:54:47+08:00", "Pending", "-", "Total: 9007199254740993", "Next token: next-cursor"} {
		if !strings.Contains(text.String(), value) {
			t.Errorf("text missing %q: %s", value, text.String())
		}
	}
}

func TestListPreCacheImageUpstreamFieldsPreserved(t *testing.T) {
	response := map[string]any{
		"PreCacheImageList": []any{
			map[string]any{
				"PreCacheImageId":           "cache-rich",
				"Image":                     "example:latest",
				"Status":                    "Success",
				"IdleTTL":                   "10m",
				"ExpireTime":                "2026-11-17T15:30:00+08:00",
				"PreCacheImageRepositoryId": "pcir-puifbz7k",
			},
			map[string]any{
				"PreCacheImageId": "cache-sparse",
				"Image":           "other:latest",
				"Status":          "Pending",
			},
		},
		"NextToken": "next-205", "TotalCount": json.Number("2"),
	}
	cp := &fakeListControlPlane{response: response}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(t.Context(), command.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.Data, apivalue.Object(response)) {
		t.Fatalf("wire data changed: %v", result.Data)
	}
	items, err := result.Data.(apivalue.Object).ReadObjects("PreCacheImageList")
	if err != nil {
		t.Fatal(err)
	}
	if items[0].String("IdleTTL") != "10m" || items[0].String("ExpireTime") != "2026-11-17T15:30:00+08:00" || items[0].String("PreCacheImageRepositoryId") != "pcir-puifbz7k" {
		t.Fatalf("first item fields = %#v", items[0])
	}
	for _, key := range []string{"IdleTTL", "ExpireTime", "PreCacheImageRepositoryId"} {
		if _, ok := items[1][key]; ok {
			t.Fatalf("second item must not synthesize %s: %#v", key, items[1])
		}
	}
	var text bytes.Buffer
	result.Text(&text)
	out := text.String()
	for _, value := range []string{"cache-rich", "cache-sparse", "Total: 2", "Next token: next-205"} {
		if !strings.Contains(out, value) {
			t.Errorf("text missing %q: %s", value, out)
		}
	}
}

func TestListEmptyAndFailureResponses(t *testing.T) {
	cause := errors.New("service unavailable")
	for _, tc := range []struct {
		name     string
		response any
		err      error
		wantErr  bool
	}{
		{"empty", map[string]any{"PreCacheImageList": []any{}, "NextToken": ""}, nil, false},
		{"bad array", map[string]any{"PreCacheImageList": "invalid"}, nil, true},
		{"null item", map[string]any{"PreCacheImageList": []any{nil}}, nil, true},
		{"missing response", nil, nil, true},
		{"service error", nil, cause, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeListControlPlane{response: tc.response, err: tc.err}
			runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatal(err)
			}
			result, err := runtime.Handler.Run(t.Context(), command.Request{})
			if (err != nil) != tc.wantErr {
				t.Fatalf("error=%v, expected failure=%v", err, tc.wantErr)
			}
			if tc.err != nil && !errors.Is(err, cause) {
				t.Fatalf("service error lost: %v", err)
			}
			if err == nil {
				var text bytes.Buffer
				result.Text(&text)
				if !strings.Contains(text.String(), "No image pre-cache tasks found") || strings.Contains(text.String(), "Total:") || strings.Contains(text.String(), "Next token:") {
					t.Fatalf("empty list text: %s", text.String())
				}
			}
		})
	}
}

func TestStandardPaginationRendersOptionalTotal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response apivalue.Object
		want     string
	}{
		{"default count", apivalue.Object{"NextToken": "", "TotalCount": 0}, "No image pre-cache tasks found\nTotal: 0\n"},
		{"omitted count", apivalue.Object{"NextToken": ""}, "No image pre-cache tasks found\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var text bytes.Buffer
			renderList(&text, tc.response, nil)
			if text.String() != tc.want {
				t.Errorf("text = %q, want %q", text.String(), tc.want)
			}
		})
	}
}

func TestVolumePaginationLeavesServiceLimitsToAPI(t *testing.T) {
	const raw = `{"Offset":20001,"NextToken":"","PreCacheType":"image_volume","Filters":[{"Name":"pre-cache-image-repository-id","Values":["pcir-test"]}]}`
	cp := &fakeListControlPlane{response: map[string]any{"PreCacheImageList": []any{}, "NextToken": ""}}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"request": {Name: "request", Type: command.FlagString, String: raw, Changed: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"Offset": json.Number("20001"), "NextToken": "", "PreCacheType": "image_volume", "Filters": []any{map[string]any{"Name": "pre-cache-image-repository-id", "Values": []any{"pcir-test"}}}}
	if !reflect.DeepEqual(cp.request, want) {
		t.Fatalf("service request changed: %#v", cp.request)
	}
}

func TestListCursorNullPassthrough(t *testing.T) {
	for _, raw := range []string{
		`{"MaxResults":20,"NextToken":null}`,
		`{"MaxResults":null,"NextToken":"abc"}`,
	} {
		t.Run(raw, func(t *testing.T) {
			cp := &fakeListControlPlane{response: map[string]any{"PreCacheImageList": []any{}}}
			runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatal(err)
			}
			_, err = runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
				"request": {Name: "request", Type: command.FlagString, String: raw, Changed: true},
			}})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := json.Marshal(cp.request); err != nil || string(got) != raw {
				t.Fatalf("request = %s, want %s, err = %v", got, raw, err)
			}
		})
	}
}
