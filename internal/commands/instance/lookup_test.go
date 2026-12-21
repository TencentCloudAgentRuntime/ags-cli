package instance

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

type fakeLookupControlPlane struct {
	action   string
	request  map[string]any
	response any
	err      error
}

func (f *fakeLookupControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action, f.request = action, request
	if f.err != nil {
		return nil, f.err
	}
	return apivalue.Decode(f.response)
}

func positionalRequest(ids ...string) command.Request {
	request := command.Request{Args: ids, ArgValues: map[string]string{}}
	if len(ids) > 0 {
		request.ArgValues["instance-ids"] = ids[0]
	}
	return request
}

func TestLookupUsesPublishedContract(t *testing.T) {
	api := apicli.BindingFor("instance.lookup")
	catalog := apimeta.Get()
	action, ok := catalog.Action("DescribeSandboxInstances")
	if !ok || api.Action != action.Action || api.RequestType != action.Request || api.ResponseType != action.Response {
		t.Fatalf("lookup API identity differs from published contract: %+v", api)
	}
	fields := map[string]bool{}
	for _, field := range api.Fields {
		fields[field.Name] = true
	}
	for member := range catalog.Members(action.Request) {
		if !member.Disabled && !fields[member.Name] {
			t.Errorf("lookup omits published field %s", member.Name)
		}
		delete(fields, member.Name)
	}
	if len(fields) != 0 {
		t.Errorf("lookup has unknown fields: %v", fields)
	}
	module := lookupDef()
	if module.API == nil || module.Source != command.SourceMixedAPI || !module.Spec.Args[0].Repeatable {
		t.Fatal("lookup lost its generated contract or variadic positional IDs")
	}
}

func TestLookupPreservesRequestAndResponse(t *testing.T) {
	response := map[string]any{"InstanceSet": []any{
		map[string]any{"InstanceId": "ins-b", "ToolId": "tool-b", "Status": "PAUSED", "Extension": nil},
		map[string]any{"InstanceId": "ins-a", "ToolId": "tool-a", "Status": "RUNNING"},
	}, "RequestId": "request-test"}
	cp := &fakeLookupControlPlane{response: response}
	runtime, err := lookupDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(t.Context(), positionalRequest("ins-b", "ins-a", "ins-b"))
	if err != nil {
		t.Fatal(err)
	}
	if cp.action != "DescribeSandboxInstances" || !reflect.DeepEqual(cp.request, map[string]any{"InstanceIds": []string{"ins-b", "ins-a", "ins-b"}}) {
		t.Fatalf("unexpected call: %s %#v", cp.action, cp.request)
	}
	if !reflect.DeepEqual(result.Data, apivalue.Object(response)) || result.MetaExtra["Action"] != cp.action {
		t.Fatalf("response or metadata changed: %#v", result)
	}
	var text bytes.Buffer
	result.Text(&text)
	first, second := strings.Index(text.String(), "ins-b"), strings.Index(text.String(), "ins-a")
	if first < 0 || second < 0 || first >= second || !strings.Contains(text.String(), "PAUSED") {
		t.Fatalf("text lost response order or status: %s", &text)
	}
}

func TestLookupEmptyResponseIsSuccessful(t *testing.T) {
	cp := &fakeLookupControlPlane{response: map[string]any{"InstanceSet": []any{}}}
	runtime, err := lookupDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(t.Context(), positionalRequest("ins-missing"))
	if err != nil {
		t.Fatal(err)
	}
	var text bytes.Buffer
	result.Text(&text)
	if text.String() != "No instances found\n" || result.Failure != nil {
		t.Fatalf("empty lookup failed: %#v %q", result, &text)
	}
}

func TestLookupAcceptsIDBoundaries(t *testing.T) {
	for _, ids := range [][]string{{"ins-a"}, {strings.Repeat("a", 64)}, slices.Repeat([]string{"ins-a"}, 100)} {
		cp := &fakeLookupControlPlane{response: map[string]any{"InstanceSet": []any{}}}
		runtime, err := lookupDef().Build(command.Deps{ControlPlane: cp})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := runtime.Handler.Run(t.Context(), positionalRequest(ids...)); err != nil {
			t.Fatalf("valid %d-ID lookup rejected: %v", len(ids), err)
		}
		if !reflect.DeepEqual(cp.request["InstanceIds"], ids) {
			t.Fatalf("IDs changed before service validation: %#v", cp.request)
		}
	}
}

func TestLookupRejectsMalformedResponsesAndPreservesErrors(t *testing.T) {
	for _, response := range []any{
		nil, "invalid", map[string]any{}, map[string]any{"InstanceSet": nil},
		map[string]any{"InstanceSet": "invalid"}, map[string]any{"InstanceSet": []any{nil}},
		map[string]any{"InstanceSet": []any{map[string]any{}}},
		map[string]any{"InstanceSet": []any{map[string]any{"InstanceId": 1}}},
	} {
		cp := &fakeLookupControlPlane{response: response}
		runtime, err := lookupDef().Build(command.Deps{ControlPlane: cp})
		if err != nil {
			t.Fatal(err)
		}
		if result, err := runtime.Handler.Run(t.Context(), positionalRequest("ins-a")); err == nil || result != nil {
			t.Fatalf("malformed response succeeded: %#v, %v", result, err)
		}
	}
	want := errors.New("control plane unavailable")
	runtime, err := lookupDef().Build(command.Deps{ControlPlane: &fakeLookupControlPlane{err: want}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Handler.Run(t.Context(), positionalRequest("ins-a")); !errors.Is(err, want) {
		t.Fatalf("control-plane error lost: %v", err)
	}
}
