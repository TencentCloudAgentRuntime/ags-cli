package session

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

type fixtureControlPlane struct {
	response apivalue.Object
	err      error
}

func (f fixtureControlPlane) Call(context.Context, string, map[string]any) (apivalue.Object, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.response, nil
}

func sessionResponseFixture(id string) apivalue.Object {
	switch id {
	case "session.space.create", "session.space.get", "session.space.update":
		return apivalue.Object{
			"SessionSpace": map[string]any{"SpaceId": "space-1", "Name": "demo", "Status": "ACTIVE"},
			"RequestId":    "req-space",
		}
	case "session.create", "session.get", "session.update":
		return apivalue.Object{
			"Session":   map[string]any{"SessionId": "session-test", "Title": "chat", "EventCount": 1},
			"RequestId": "req-session",
		}
	case "session.event.append":
		return apivalue.Object{
			"Event":     map[string]any{"EventId": "evt-1", "Author": "user", "Content": "hello"},
			"RequestId": "req-event",
		}
	case "session.space.list":
		return apivalue.Object{
			"SessionSpaces": []any{map[string]any{"SpaceId": "space-1", "Name": "demo", "Status": "ACTIVE"}},
			"TotalCount":    1,
			"RequestId":     "req-list",
		}
	case "session.list":
		return apivalue.Object{
			"Sessions":   []any{map[string]any{"SessionId": "session-test", "Title": "chat", "EventCount": 1}},
			"TotalCount": 1,
			"RequestId":  "req-list",
		}
	case "session.event.list":
		return apivalue.Object{
			"Events":     []any{map[string]any{"EventId": "evt-1", "Author": "user", "Content": "hello"}},
			"TotalCount": 1,
			"RequestId":  "req-events",
		}
	case "session.space.delete", "session.delete":
		return apivalue.Object{"RequestId": "req-delete"}
	default:
		return apivalue.Object{"RequestId": "req-unknown"}
	}
}

func sessionRequestBody(id string) string {
	session := map[string]any{"SpaceId": "space-1", "UserId": "user-1", "SessionId": "session-test"}
	var body map[string]any
	switch id {
	case "session.space.create":
		body = map[string]any{"Name": "demo"}
	case "session.space.delete", "session.space.get":
		body = map[string]any{"SpaceId": "space-1"}
	case "session.space.update":
		body = map[string]any{"SpaceId": "space-1", "Name": "renamed"}
	case "session.create":
		body = map[string]any{"SpaceId": "space-1", "UserId": "user-1"}
	case "session.delete", "session.get", "session.update":
		body = session
	case "session.list":
		body = map[string]any{"SpaceId": "space-1", "UserIds": []string{"user-1"}}
	case "session.event.append":
		body = map[string]any{
			"SpaceId": "space-1", "UserId": "user-1", "SessionId": "session-test",
			"Event": map[string]any{"Author": "user", "Content": map[string]any{"Role": "user"}},
		}
	case "session.event.list":
		body = session
	case "session.space.list":
		body = map[string]any{}
	default:
		body = map[string]any{}
	}
	raw, _ := json.Marshal(body)
	return string(raw)
}

func TestSessionModuleOwnsTextWithoutChangingResponse(t *testing.T) {
	data := map[string]any{"Session": map[string]any{"SessionId": "session-test", "CreateTime": "created", "UpdateTime": "updated"}, "RequestId": "request-test"}
	module := sessionDef(command.APIBinding{Spec: command.Spec{ID: "session.get", Path: []string{"session", "get"}}, Action: "DescribeSession"})
	if module.Source != command.SourceMixedAPI || module.API == nil {
		t.Fatal("module lost generated API identity")
	}
	runtime, err := module.Build(command.Deps{ControlPlane: fixtureControlPlane{response: data}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(t.Context(), command.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.Data, apivalue.Object(data)) || result.Text == nil {
		t.Fatal("response changed or text renderer absent")
	}
	var text bytes.Buffer
	result.Text(&text)
	rendered := text.String()
	if text.Len() == 0 {
		t.Fatal("module did not render text")
	}
	if strings.HasPrefix(strings.TrimSpace(rendered), "{") {
		t.Fatalf("session.get rendered raw JSON, want custom text: %s", rendered)
	}
	if !strings.Contains(rendered, "SessionId:") || !strings.Contains(rendered, "session-test") {
		t.Fatalf("session.get text missing session details: %s", rendered)
	}
}

func TestSessionDefsRegisterMixedAPITextForAllCommands(t *testing.T) {
	defs := Defs()
	if len(defs) != 12 {
		t.Fatalf("session command count=%d, want 12", len(defs))
	}
	for _, def := range defs {
		t.Run(def.Spec.ID, func(t *testing.T) {
			if def.Source != command.SourceMixedAPI || def.API == nil {
				t.Fatal("expected mixed API binding")
			}
			runtime, err := def.Build(command.Deps{ControlPlane: fixtureControlPlane{response: sessionResponseFixture(def.Spec.ID)}})
			if err != nil {
				t.Fatal(err)
			}
			if runtime.Renderer != nil {
				t.Fatal("session commands must not set Runtime.Renderer")
			}
			req := command.Request{Flags: map[string]command.FlagValue{
				"request": {Changed: true, String: sessionRequestBody(def.Spec.ID)},
			}}
			result, err := runtime.Handler.Run(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if result.Text == nil {
				t.Fatal("missing custom text renderer")
			}
			var text bytes.Buffer
			result.Text(&text)
			rendered := strings.TrimSpace(text.String())
			if rendered == "" {
				t.Fatal("empty custom text")
			}
			if strings.HasPrefix(rendered, "{") {
				t.Fatalf("rendered raw JSON: %s", rendered)
			}
		})
	}
}

func TestSessionDefRequestBuildFailure(t *testing.T) {
	def := sessionDef(command.APIBinding{Spec: command.Spec{ID: "session.get", Path: []string{"session", "get"}}, Action: "DescribeSession"})
	runtime, err := def.Build(command.Deps{ControlPlane: fixtureControlPlane{}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"request": {Changed: true, String: "bad"},
	}})
	if err == nil {
		t.Fatal("expected request build error")
	}
	if result != nil && result.Text != nil {
		t.Fatal("Text set on request build failure")
	}
}

func TestSessionDefExecutorFailure(t *testing.T) {
	def := sessionDef(command.APIBinding{Spec: command.Spec{ID: "session.get", Path: []string{"session", "get"}}, Action: "DescribeSession"})
	runtime, err := def.Build(command.Deps{ControlPlane: fixtureControlPlane{err: errors.New("cloud rejected")}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(t.Context(), command.Request{})
	if err == nil {
		t.Fatal("expected control plane error")
	}
	if result != nil && result.Text != nil {
		t.Fatal("Text set on executor failure")
	}
}

func TestSessionTextRendererRejectsUnknownCommand(t *testing.T) {
	_, err := sessionTextRenderer("session.unknown", map[string]any{"RequestId": "req"})
	if err == nil || !strings.Contains(err.Error(), `unsupported session command "session.unknown"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}
