package list

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type fakeControlPlane struct {
	calls    int
	action   string
	request  map[string]any
	response any
	err      error
}

func (f *fakeControlPlane) Call(_ context.Context, action string, request map[string]any) (any, error) {
	f.calls++
	f.action, f.request = action, request
	return f.response, f.err
}

func TestListRequestAndPresentationPreserveWireData(t *testing.T) {
	const filters = `[{"Name":"image","Values":["Registry.EXAMPLE:443/Mixed_Name%+","Other/Repo-1"]},{"Name":"pre-cache-image-repository-id","Values":["pcrepo-test"]}]`
	var wantFilters []any
	if err := json.Unmarshal([]byte(filters), &wantFilters); err != nil {
		t.Fatal(err)
	}
	response := map[string]any{
		"PreCacheImageList": []any{
			map[string]any{"PreCacheImageId": "cache-ready", "Image": "example:latest", "Status": "Success", "ReadyTime": "2026-11-09T22:54:47+08:00", "Future": json.Number("9007199254740993")},
			map[string]any{"PreCacheImageId": "cache-pending", "Image": "other:latest", "Status": "Pending"},
		},
		"NextToken": "next-cursor", "TotalCount": json.Number("9007199254740993"),
	}
	cp := &fakeControlPlane{response: response}
	runtime, err := Module().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"filters":          {Name: "filters", Type: command.FlagString, String: filters, Changed: true},
		"max-results":      {Name: "max-results", Type: command.FlagInt, Int: 20, Changed: true},
		"next-token":       {Name: "next-token", Type: command.FlagString, String: "previous-cursor", Changed: true},
		"need-total-count": {Name: "need-total-count", Type: command.FlagBool, Bool: false, Changed: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"Filters": wantFilters, "MaxResults": 20, "NextToken": "previous-cursor", "NeedTotalCount": false}
	if cp.action != "DescribePreCacheImageList" || !reflect.DeepEqual(cp.request, want) {
		t.Fatalf("action=%s request=%v", cp.action, cp.request)
	}
	if !reflect.DeepEqual(result.Data, response) {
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
			cp := &fakeControlPlane{response: tc.response, err: tc.err}
			runtime, err := Module().Build(command.Deps{ControlPlane: cp})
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

func jsonRequest(raw string) command.Request {
	return command.Request{Flags: map[string]command.FlagValue{
		"request": {Type: command.FlagString, Changed: true, String: raw},
	}}
}

func TestListStandardPagination(t *testing.T) {
	intFlag := func(n int) command.FlagValue {
		return command.FlagValue{Type: command.FlagInt, Int: n, Changed: true}
	}
	for _, tc := range []struct {
		name, wire string
		flags      map[string]command.FlagValue
	}{
		{"explicit zero", `{"Offset":0}`, map[string]command.FlagValue{"offset": intFlag(0)}},
		{"later page", `{"Limit":20,"Offset":20}`, map[string]command.FlagValue{"offset": intFlag(20), "limit": intFlag(20)}},
		{"minimum limit", `{"Limit":1}`, map[string]command.FlagValue{"limit": intFlag(1)}},
		{"maximum limit", `{"Limit":100}`, map[string]command.FlagValue{"limit": intFlag(100)}},
		{"omit total", `{"NeedTotalCount":false,"Offset":0}`, map[string]command.FlagValue{"offset": intFlag(0), "need-total-count": {Type: command.FlagBool, Changed: true}}},
		{"empty token", `{"NextToken":"","Offset":0}`, map[string]command.FlagValue{"offset": intFlag(0), "next-token": {Type: command.FlagString, Changed: true}}},
	} {
		for mode, req := range map[string]command.Request{"flags": {Flags: tc.flags}, "JSON": jsonRequest(tc.wire)} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				cp := &fakeControlPlane{response: map[string]any{"PreCacheImageList": []any{}, "NextToken": ""}}
				runtime, err := Module().Build(command.Deps{ControlPlane: cp})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := runtime.Handler.Run(t.Context(), req); err != nil {
					t.Fatal(err)
				}
				wire, err := json.Marshal(cp.request)
				if err != nil || cp.calls != 1 || cp.action != "DescribePreCacheImageList" || string(wire) != tc.wire {
					t.Fatalf("calls=%d action=%q request=%s want=%s err=%v", cp.calls, cp.action, wire, tc.wire, err)
				}
			})
		}
	}
}

func TestPaginationIntegerTypes(t *testing.T) {
	if err := validatePaginationRequest(map[string]any{"Offset": int64(0), "Limit": int64(100)}); err != nil {
		t.Fatal(err)
	}
	if err := validatePaginationRequest(map[string]any{"Offset": float64(1)}); err == nil {
		t.Fatal("unexpectedly accepted a floating-point offset")
	}
}

func TestListInvalidPagination(t *testing.T) {
	intFlag := func(n int) command.FlagValue {
		return command.FlagValue{Type: command.FlagInt, Int: n, Changed: true}
	}
	tokenFlag := func(token string) command.FlagValue {
		return command.FlagValue{Type: command.FlagString, String: token, Changed: true}
	}
	assertRejected := func(t *testing.T, req command.Request) *output.Failure {
		t.Helper()
		cp := &fakeControlPlane{}
		runtime, err := Module().Build(command.Deps{ControlPlane: cp})
		if err != nil {
			t.Fatal(err)
		}
		_, err = runtime.Handler.Run(t.Context(), req)
		var failure *output.CLIError
		if cp.calls != 0 || !errors.As(err, &failure) || failure.ExitCode != output.ExitUsage ||
			failure.Failure.Code != "INVALID_PAGINATION" || failure.Failure.Kind != output.KindUsage {
			t.Fatalf("calls=%d err=%+v, want INVALID_PAGINATION with exit 2 and no calls", cp.calls, err)
		}
		return failure.Failure
	}
	for _, tc := range []struct {
		name, raw string
		flags     map[string]command.FlagValue
	}{
		{"negative offset", `{"Offset":-1}`, map[string]command.FlagValue{"offset": intFlag(-1)}},
		{"zero limit", `{"Limit":0}`, map[string]command.FlagValue{"limit": intFlag(0)}},
		{"negative limit", `{"Limit":-1}`, map[string]command.FlagValue{"limit": intFlag(-1)}},
		{"limit too large", `{"Limit":101}`, map[string]command.FlagValue{"limit": intFlag(101)}},
		{"offset and max results", `{"Offset":0,"MaxResults":30}`, map[string]command.FlagValue{"offset": intFlag(0), "max-results": intFlag(30)}},
		{"offset and token", `{"Offset":0,"NextToken":"cur"}`, map[string]command.FlagValue{"offset": intFlag(0), "next-token": tokenFlag("cur")}},
		{"limit and max results", `{"Limit":10,"MaxResults":10}`, map[string]command.FlagValue{"limit": intFlag(10), "max-results": intFlag(10)}},
		{"limit and token", `{"Limit":10,"NextToken":"cur"}`, map[string]command.FlagValue{"limit": intFlag(10), "next-token": tokenFlag("cur")}},
	} {
		t.Run(tc.name+"/flags", func(t *testing.T) {
			assertRejected(t, command.Request{Flags: tc.flags})
		})
		t.Run(tc.name+"/JSON", func(t *testing.T) {
			assertRejected(t, jsonRequest(tc.raw))
		})
	}
	for _, field := range []string{"Offset", "Limit"} {
		for _, value := range []string{`"0"`, `true`, `1.5`, `9223372036854775808`} {
			t.Run(field+"/"+value, func(t *testing.T) {
				assertRejected(t, jsonRequest(fmt.Sprintf(`{"%s":%s}`, field, value)))
			})
		}
	}

	for _, tc := range []struct{ raw, message string }{
		{`{"Offset":null}`, "--offset/Offset"},
		{`{"Limit":null}`, "--limit/Limit"},
		{`{"Offset":null,"MaxResults":1}`, "--offset/Offset"},
		{`{"Limit":null,"MaxResults":1}`, "--limit/Limit"},
		{`{"Offset":0,"NextToken":null}`, "cannot be combined"},
		{`{"Offset":0,"MaxResults":null}`, "cannot be combined"},
		{`{"MaxResults":null}`, "cannot be null"},
		{`{"NextToken":null}`, "cannot be null"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			failure := assertRejected(t, jsonRequest(tc.raw))
			if !strings.Contains(failure.Message, tc.message) || !strings.Contains(failure.Hint, "Omit unused pagination fields") || !strings.Contains(failure.Hint, "null") {
				t.Fatalf("unexpected null guidance: %+v", failure)
			}
		})
	}
}
