package identity

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// fakeCP implements identity.ControlPlane for testing.
type fakeCP struct {
	action  string
	request map[string]any
	resp    apivalue.Object
	err     error
}

func (f *fakeCP) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	return f.resp, f.err
}

// --- identity create ---

func TestIdentityCreate(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{"WorkloadIdentityId": "wi-abc"}}
	mod := createDef()
	rt, err := mod.Build(command.Deps{ControlPlane: fake})
	if err != nil {
		t.Fatal(err)
	}
	result, err := rt.Handler.Run(context.Background(), command.Request{
		Flags: map[string]command.FlagValue{
			"name":                       {String: "test-agent", Changed: true},
			"allowed-oauth2-return-urls": {Strings: []string{"https://cb.example.com"}, Changed: true},
			"tags":                       {Strings: []string{" env =prod", "team=ai=2026"}, Changed: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "CreateWorkloadIdentity")
	assertEqual(t, "Name", fake.request["Name"], "test-agent")
	urls := fake.request["AllowedOAuth2ReturnUrls"].([]string)
	assertEqual(t, "urls[0]", urls[0], "https://cb.example.com")
	tags := fake.request["Tags"].([]map[string]any)
	assertEqual(t, "tag count", fmt.Sprint(len(tags)), "2")
	assertEqual(t, "tag[0].Key", tags[0]["Key"], "env")
	assertEqual(t, "tag[1].Value", tags[1]["Value"], "ai=2026")
	data := result.Data.(apivalue.Object)
	assertEqual(t, "WorkloadIdentityId", data["WorkloadIdentityId"], "wi-abc")
}

// --- identity list ---

func TestIdentityList(t *testing.T) {
	item := map[string]any{
		"WorkloadIdentityId":      "wi-1",
		"Name":                    "agent-1",
		"AllowedOAuth2ReturnUrls": []any{"https://example.com/callback"},
		"Tags":                    []any{map[string]any{"Key": "env", "Value": "test"}},
	}
	fake := &fakeCP{resp: map[string]any{
		"WorkloadIdentitySet": []any{item},
		"TotalCount":          1,
	}}
	mod := listDef()
	rt, _ := mod.Build(command.Deps{ControlPlane: fake})
	result, err := rt.Handler.Run(context.Background(), command.Request{
		Flags: map[string]command.FlagValue{
			"identity-ids": {String: "wi-1,wi-2", Changed: true},
			"filter":       {Strings: []string{"tag-key=env"}, Changed: true},
			"limit":        {Int: 10, Changed: true},
			"offset":       {Int: 0},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "DescribeWorkloadIdentityList")
	ids := fake.request["WorkloadIdentityIds"].([]string)
	assertEqual(t, "ids count", fmt.Sprint(len(ids)), "2")
	data := result.Data.(apivalue.Object)
	if got := data["WorkloadIdentitySet"]; !reflect.DeepEqual(got, []any{item}) {
		t.Errorf("WorkloadIdentitySet = %#v, want %#v", got, []any{item})
	}
}

// --- identity get ---

func TestIdentityGet(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{
		"WorkloadIdentitySet": []any{
			map[string]any{"WorkloadIdentityId": "wi-x", "Name": "my-id"},
		},
	}}
	mod := getDef()
	rt, _ := mod.Build(command.Deps{ControlPlane: fake})
	result, err := rt.Handler.Run(context.Background(), command.Request{
		Args:  []string{"wi-x"},
		Flags: map[string]command.FlagValue{},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "DescribeWorkloadIdentityList")
	ids := fake.request["WorkloadIdentityIds"].([]string)
	assertEqual(t, "id", ids[0], "wi-x")
	data := result.Data.(map[string]any)
	assertEqual(t, "Name", data["Name"], "my-id")
}

func TestIdentityGetNotFound(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{"WorkloadIdentitySet": []any{}}}
	mod := getDef()
	rt, _ := mod.Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{
		Args:  []string{"wi-notexist"},
		Flags: map[string]command.FlagValue{},
	})
	if err == nil {
		t.Fatal("expected error for not found")
	}
}

// --- identity update ---

func TestIdentityUpdate(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	mod := updateDef()
	rt, _ := mod.Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{
		Args: []string{"wi-upd"},
		Flags: map[string]command.FlagValue{
			"name":                       {String: "new-name", Changed: true},
			"allowed-oauth2-return-urls": {Strings: []string{"https://new.cb"}, Changed: true},
			"tags":                       {Strings: []string{"k=v"}, Changed: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "UpdateWorkloadIdentity")
	assertEqual(t, "WorkloadIdentityId", fake.request["WorkloadIdentityId"], "wi-upd")
	assertEqual(t, "Name", fake.request["Name"], "new-name")
}

func TestIdentityUpdateNoFields(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	mod := updateDef()
	rt, _ := mod.Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{
		Args: []string{"wi-upd"},
		Flags: map[string]command.FlagValue{
			"name":                       {},
			"allowed-oauth2-return-urls": {},
			"tags":                       {},
		},
	})
	if err == nil {
		t.Fatal("expected error when no fields provided")
	}
}

func TestIdentityEmptyReturnURLsNormalizeToEmptySlice(t *testing.T) {
	for _, tc := range []struct {
		name string
		def  command.Def
		args []string
	}{
		{"update", updateDef(), []string{"wi-upd"}},
		{"create", createDef(), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeCP{resp: map[string]any{"WorkloadIdentityId": "wi-1"}}
			rt, err := tc.def.Build(command.Deps{ControlPlane: fake})
			if err != nil {
				t.Fatal(err)
			}
			_, err = rt.Handler.Run(t.Context(), command.Request{
				Args: tc.args,
				Flags: map[string]command.FlagValue{
					"allowed-oauth2-return-urls": {Strings: []string{""}, Changed: true},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			urls, ok := fake.request["AllowedOAuth2ReturnUrls"].([]string)
			if !ok || urls == nil || len(urls) != 0 {
				t.Fatalf("AllowedOAuth2ReturnUrls = %#v, want non-nil empty slice", fake.request["AllowedOAuth2ReturnUrls"])
			}
		})
	}
}

// --- identity delete ---

func TestIdentityDelete(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	mod := deleteDef()
	rt, _ := mod.Build(command.Deps{ControlPlane: fake})
	result, err := rt.Handler.Run(context.Background(), command.Request{
		Args:  []string{"wi-del"},
		Flags: map[string]command.FlagValue{},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "DeleteWorkloadIdentity")
	assertEqual(t, "WorkloadIdentityId", fake.request["WorkloadIdentityId"], "wi-del")
	data := result.Data.(map[string]any)
	assertEqual(t, "Deleted", fmt.Sprint(data["Deleted"]), "true")
}

// --- identity token create ---

func TestIdentityTokenCreate(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{"WorkloadAccessToken": "eyJ-long-token-here"}}
	mod := tokenCreateDef()
	rt, _ := mod.Build(command.Deps{ControlPlane: fake})
	result, err := rt.Handler.Run(context.Background(), command.Request{
		Flags: map[string]command.FlagValue{
			"identity-id": {String: "wi-tok", Changed: true},
			"user-id":     {String: "user-123", Changed: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "CreateWorkloadAccessTokenForUserId")
	assertEqual(t, "WorkloadIdentityId", fake.request["WorkloadIdentityId"], "wi-tok")
	assertEqual(t, "UserId", fake.request["UserId"], "user-123")
	data := result.Data.(apivalue.Object)
	if data["WorkloadAccessToken"] == nil {
		t.Error("expected WorkloadAccessToken in result")
	}
}

// --- helper ---

func assertEqual(t *testing.T, field string, got, want any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s = %v, want %v", field, got, want)
	}
}
