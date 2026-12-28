package apicli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
)

type closedPipeWriter struct{}

func (closedPipeWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func assertSingleJSONDocument(t *testing.T, dec *json.Decoder) {
	t.Helper()
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		t.Fatalf("trailing JSON after document: %v", err)
	}
}

type stubControlPlane struct {
	response apivalue.Object
	err      error
}

func (s stubControlPlane) Call(context.Context, string, map[string]any) (apivalue.Object, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.response, nil
}

func TestNewDefSetsTextRendererOnSuccess(t *testing.T) {
	presigned := "https://cos.example.com/pkg.tgz?sign=abc&expires=123&tag=<v1>"
	data := map[string]any{
		"RequestId":   "req-test",
		"Future":      json.Number("9007199254740993"),
		"Extra":       true,
		"DownloadURL": presigned,
	}
	cp := stubControlPlane{response: apivalue.Object(data)}
	def := NewDef(BindingFor("gpu.group.rename"))
	runtime, err := def.Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	reqBody, _ := json.Marshal(map[string]any{"ResourceGroupId": "gpug-test", "Name": "renamed"})
	result, err := runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"request": {Changed: true, String: string(reqBody)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Text == nil {
		t.Fatal("result.Text missing on success")
	}
	if !reflect.DeepEqual(result.Data, apivalue.Object(data)) {
		t.Fatalf("Data changed: %#v", result.Data)
	}
	if result.MetaExtra["Action"] != "ModifyGPUResourceGroup" {
		t.Fatalf("MetaExtra changed: %#v", result.MetaExtra)
	}
	var text bytes.Buffer
	result.Text(&text)
	dec := json.NewDecoder(bytes.NewReader(text.Bytes()))
	dec.UseNumber()
	var decoded map[string]any
	if err := dec.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, data) {
		t.Fatalf("text JSON = %#v, want %#v", decoded, data)
	}
	assertSingleJSONDocument(t, dec)
	rendered := text.String()
	if !strings.Contains(rendered, presigned) {
		t.Fatalf("text missing raw presigned URL: %s", rendered)
	}
	for _, esc := range []string{`\u0026`, `\u003c`, `\u003e`} {
		if strings.Contains(rendered, esc) {
			t.Fatalf("text escaped HTML in URL (%s): %s", esc, rendered)
		}
	}
	if !strings.Contains(rendered, "\n  ") {
		t.Fatal("expected indented JSON")
	}
}

func TestNewDefRuntimeRendererNilResult(t *testing.T) {
	def := NewDef(BindingFor("registry.list"))
	runtime, err := def.Build(command.Deps{ControlPlane: stubControlPlane{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Renderer.Render(t.Context(), nil); err != nil {
		t.Fatalf("Renderer(nil) err=%v, want nil", err)
	}
}

func TestNewDefRequestBuildFailureLeavesTextUnset(t *testing.T) {
	def := NewDef(BindingFor("gpu.group.rename"))
	runtime, err := def.Build(command.Deps{ControlPlane: stubControlPlane{}})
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

func TestNewDefControlPlaneErrorLeavesTextUnset(t *testing.T) {
	cp := stubControlPlane{err: errors.New("cloud rejected")}
	def := NewDef(BindingFor("registry.list"))
	runtime, err := def.Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{})
	result, err := runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"request": {Changed: true, String: string(body)},
	}})
	if err == nil {
		t.Fatal("expected control plane error")
	}
	if result != nil && result.Text != nil {
		t.Fatal("Text set on error path")
	}
}

func TestNewDefEmptyDataStillRendersText(t *testing.T) {
	cp := stubControlPlane{response: apivalue.Object{}}
	def := NewDef(BindingFor("registry.list"))
	runtime, err := def.Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{})
	result, err := runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"request": {Changed: true, String: string(body)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Text == nil {
		t.Fatal("Text missing for empty response object")
	}
	var text bytes.Buffer
	result.Text(&text)
	if strings.TrimSpace(text.String()) != "{}" {
		t.Fatalf("text = %q", text.String())
	}
	dec := json.NewDecoder(bytes.NewReader(text.Bytes()))
	dec.UseNumber()
	var decoded map[string]any
	if err := dec.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	assertSingleJSONDocument(t, dec)
}

func TestNewDefRuntimeRendererPropagatesWriteError(t *testing.T) {
	for _, tc := range []struct {
		name string
		data apivalue.Object
	}{
		{"populated", apivalue.Object{"RequestId": "req-test", "Future": json.Number("9007199254740993")}},
		{"empty", apivalue.Object{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := stubControlPlane{response: tc.data}
			def := NewDef(BindingFor("registry.list"))
			ios := &iostreams.IOStreams{Out: closedPipeWriter{}, ErrOut: io.Discard}
			runtime, err := def.Build(command.Deps{ControlPlane: cp, IO: ios})
			if err != nil {
				t.Fatal(err)
			}
			body, _ := json.Marshal(map[string]any{})
			result, err := runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
				"request": {Changed: true, String: string(body)},
			}})
			if err != nil {
				t.Fatal(err)
			}
			err = runtime.Renderer.Render(t.Context(), result)
			if !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("Renderer err=%v, want %v", err, io.ErrClosedPipe)
			}
		})
	}
}

func TestNewDefTextErrPropagatesRenderErrors(t *testing.T) {
	data := apivalue.Object{"RequestId": "req-test"}
	def := NewDef(BindingFor("registry.list"))
	runtime, err := def.Build(command.Deps{ControlPlane: stubControlPlane{response: data}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"request": {Changed: true, String: "{}"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.TextErr == nil || result.Text == nil {
		t.Fatal("expected both text callbacks")
	}
	if err := result.TextErr(closedPipeWriter{}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write error = %v, want closed pipe", err)
	}
	data["unsupported"] = make(chan int)
	var unsupported *json.UnsupportedTypeError
	if err := result.TextErr(io.Discard); !errors.As(err, &unsupported) {
		t.Fatalf("encode error = %v, want unsupported type", err)
	}
}
