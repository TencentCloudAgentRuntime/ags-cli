//go:build preview

package list

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestListPaginationRequest(t *testing.T) {
	offsetZero := command.FlagValue{Type: command.FlagInt, Changed: true}
	offsetOne := command.FlagValue{Type: command.FlagInt, Int: 1, Changed: true}
	limitOne := command.FlagValue{Type: command.FlagInt, Int: 1, Changed: true}
	limitTwenty := command.FlagValue{Type: command.FlagInt, Int: 20, Changed: true}
	totalFalse := command.FlagValue{Type: command.FlagBool, Changed: true}
	emptyToken := command.FlagValue{Type: command.FlagString, Changed: true}
	for _, tc := range []struct {
		name, raw, want, id string
		flags               map[string]command.FlagValue
	}{
		{name: "default", want: `{}`},
		{name: "explicit zero flag", flags: map[string]command.FlagValue{"offset": offsetZero}, want: `{"Offset":0}`},
		{name: "explicit zero JSON", raw: `{"Offset":0}`, want: `{"Offset":0}`},
		{name: "both standard flags", flags: map[string]command.FlagValue{"offset": offsetZero, "limit": limitTwenty}, want: `{"Limit":20,"Offset":0}`},
		{name: "first page flags", flags: map[string]command.FlagValue{"offset": offsetZero, "limit": limitOne}, want: `{"Limit":1,"Offset":0}`, id: "pcimg-001"},
		{name: "second page flags", flags: map[string]command.FlagValue{"offset": offsetOne, "limit": limitOne}, want: `{"Limit":1,"Offset":1}`, id: "pcimg-002"},
		{name: "second page JSON", raw: `{"Offset":1,"Limit":1}`, want: `{"Limit":1,"Offset":1}`, id: "pcimg-002"},
		{name: "standard without total flag", flags: map[string]command.FlagValue{"offset": offsetZero, "need-total-count": totalFalse}, want: `{"NeedTotalCount":false,"Offset":0}`},
		{name: "standard without total JSON", raw: `{"Offset":0,"NeedTotalCount":false}`, want: `{"NeedTotalCount":false,"Offset":0}`},
		{name: "minimum limit", raw: `{"Limit":1}`, want: `{"Limit":1}`},
		{name: "maximum limit", raw: `{"Limit":100}`, want: `{"Limit":100}`},
		{name: "null offset in cursor mode", raw: `{"Offset":null,"MaxResults":30}`, want: `{"MaxResults":30,"Offset":null}`},
		{name: "null limit in cursor mode", raw: `{"Limit":null,"MaxResults":30}`, want: `{"Limit":null,"MaxResults":30}`},
		{name: "empty token flag", flags: map[string]command.FlagValue{"offset": offsetZero, "next-token": emptyToken}, want: `{"NextToken":"","Offset":0}`},
		{name: "empty token JSON", raw: `{"Offset":0,"NextToken":""}`, want: `{"NextToken":"","Offset":0}`},
		{name: "null token in standard mode", raw: `{"Offset":0,"NextToken":null}`, want: `{"NextToken":null,"Offset":0}`},
		{name: "null max results in standard mode", raw: `{"Offset":0,"MaxResults":null}`, want: `{"MaxResults":null,"Offset":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []any{}
			if tc.id != "" {
				rows = append(rows, map[string]any{"PreCacheImageId": tc.id})
			}
			cp := &fakeControlPlane{response: map[string]any{"PreCacheImageList": rows}}
			runtime, err := Module().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatal(err)
			}
			req := command.Request{Flags: tc.flags}
			if tc.raw != "" {
				req = jsonRequest(tc.raw)
			}
			result, err := runtime.Handler.Run(t.Context(), req)
			if err != nil || cp.calls != 1 || cp.action != "DescribePreCacheImageList" {
				t.Fatalf("action=%q calls=%d err=%v", cp.action, cp.calls, err)
			}
			wire, err := json.Marshal(cp.request)
			if err != nil || string(wire) != tc.want {
				t.Fatalf("request=%s want=%s err=%v", wire, tc.want, err)
			}
			if !reflect.DeepEqual(result.Data, cp.response) {
				t.Fatalf("response=%v want=%v", result.Data, cp.response)
			}
		})
	}
}

func TestListInvalidPagination(t *testing.T) {
	intFlag := func(n int) command.FlagValue {
		return command.FlagValue{Type: command.FlagInt, Int: n, Changed: true}
	}
	tokenFlag := func(token string) command.FlagValue {
		return command.FlagValue{Type: command.FlagString, String: token, Changed: true}
	}
	assertRejected := func(t *testing.T, req command.Request) {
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
}

func TestListPaginationRendering(t *testing.T) {
	for _, tc := range []struct {
		name, request, page, footer string
	}{
		{"standard with total", `{"Offset":0}`, `"NextToken":"","TotalCount":0`, "Total: 0\n"},
		{"standard without total", `{"Offset":0,"NeedTotalCount":false}`, `"NextToken":""`, ""},
		{"cursor", `{"MaxResults":20}`, `"NextToken":"cur"`, "Next token: cur\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := `{"PreCacheImageList":[],` + tc.page + `}`
			var response map[string]any
			if err := json.Unmarshal([]byte(wire), &response); err != nil {
				t.Fatal(err)
			}
			cp := &fakeControlPlane{response: response}
			runtime, err := Module().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatal(err)
			}
			want, err := json.Marshal(response)
			if err != nil {
				t.Fatal(err)
			}
			result, err := runtime.Handler.Run(t.Context(), jsonRequest(tc.request))
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(result.Data)
			if err != nil || string(got) != string(want) {
				t.Fatalf("JSON=%s want=%s err=%v", got, want, err)
			}
			var out strings.Builder
			result.Text(&out)
			if want := "No image pre-cache tasks found\n" + tc.footer; out.String() != want {
				t.Fatalf("text=%q want=%q", out.String(), want)
			}
		})
	}
}
