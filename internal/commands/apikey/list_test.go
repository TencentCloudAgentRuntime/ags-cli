package apikey

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

type fakeListMixedControlPlane struct {
	response apivalue.Object
	action   string
	request  map[string]any
}

func (f *fakeListMixedControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	if f.response != nil {
		return f.response, nil
	}
	name, id, status, masked, created := "unit-key", "ak-unit", "ACTIVE", "abc***", "2026-05-21T10:00:00Z"
	return apivalue.Object{"APIKeySet": []any{map[string]any{"Name": name, "KeyId": id, "Status": status, "MaskedKey": masked, "CreatedAt": created}}}, nil
}

func TestListAPIKeysAndRendersText(t *testing.T) {
	cp := &fakeListMixedControlPlane{}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "DescribeAPIKeyList" || len(cp.request) != 0 {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
	items := result.Data.(map[string]any)["Items"].([]map[string]any)
	if len(items) != 1 || items[0]["KeyId"] != "ak-unit" {
		t.Fatalf("items = %#v", items)
	}
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "KEY ID") || !strings.Contains(text.String(), "ak-unit") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestRenderEmptyAPIKeyList(t *testing.T) {
	var text bytes.Buffer
	renderAPIKeyList(&text, nil)
	if !strings.Contains(text.String(), "No API keys found") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestAPIKeyListPreservesLastUsedAtVerbatim(t *testing.T) {
	cp := &fakeListMixedControlPlane{response: apivalue.Object{
		"APIKeySet": []any{
			map[string]any{"KeyId": "ak-used", "Name": "used-key", "Status": "ACTIVE", "LastUsedAt": "2025-09-12T09:05:00Z"},
			map[string]any{"KeyId": "ak-new", "Name": "fresh-key", "Status": "ACTIVE"},
		},
	}}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{})
	if err != nil {
		t.Fatal(err)
	}
	items := result.Data.(map[string]any)["Items"].([]map[string]any)
	if items[0]["LastUsedAt"] != "2025-09-12T09:05:00Z" {
		t.Fatalf("LastUsedAt = %#v", items[0]["LastUsedAt"])
	}
	if _, ok := items[1]["LastUsedAt"]; ok {
		t.Fatalf("missing LastUsedAt was backfilled: %#v", items[1])
	}
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "ak-used") || !strings.Contains(text.String(), "ak-new") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestAPIKeyListNormalizesItemsAndConsumesRequestID(t *testing.T) {
	cp := &fakeListMixedControlPlane{response: apivalue.Object{
		"APIKeySet": []any{map[string]any{"Name": nil, "Extra": true}},
		"RequestId": "req-test", "NextToken": "next",
	}}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(t.Context(), command.Request{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"NextToken": "next", "Items": []map[string]any{{
		"Name": "", "KeyId": "", "MaskedKey": "", "Status": "", "CreatedAt": "", "Extra": true,
	}}}
	if !reflect.DeepEqual(result.Data, want) {
		t.Fatalf("data = %#v, want %#v", result.Data, want)
	}
}
