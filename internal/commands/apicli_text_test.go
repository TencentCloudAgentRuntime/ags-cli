package commands_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func TestSourceAPICliCommandsRenderJSONText(t *testing.T) {
	stableAPICLiCount = 0
	testchannel.Both(t, func(t *testing.T) {
		reg, err := commands.Registry()
		if err != nil {
			t.Fatal(err)
		}
		catalog := apimeta.Get()
		response := apivalue.Object(map[string]any{
			"RequestId": "fixture",
			"Future":    json.Number("9007199254740993"),
		})
		ios := &iostreams.IOStreams{Out: io.Discard, ErrOut: io.Discard}
		opts := invocation.Options{
			InputSource:  request.InlineOnly,
			WatchSignals: context.WithCancel,
			Config:       &config.Config{Auth: config.AuthConfig{SecretID: "mock-id", SecretKey: "mock-key"}},
			Globals:      command.Globals{NonInteractive: true},
			IO:           ios,
			Override: func(d *command.Deps) {
				d.ControlPlane = stubAPIControlPlane{response: response}
			},
		}
		var ids []string
		for _, def := range reg.Defs() {
			if def.Source != command.SourceAPICli {
				continue
			}
			ids = append(ids, def.Spec.ID)
			t.Run(def.Spec.ID, func(t *testing.T) {
				body, err := json.Marshal(mustSkeleton(t, catalog, def.Spec.ID))
				if err != nil {
					t.Fatal(err)
				}
				req := command.Request{Flags: map[string]command.FlagValue{
					"request": {Changed: true, String: string(body)},
				}}
				result, err := invocation.Execute(t.Context(), def, opts, func() (command.Request, error) { return req, nil })
				if err != nil {
					t.Fatalf("execute: %v", err)
				}
				if result == nil || result.Text == nil {
					t.Fatal("missing text renderer")
				}
				if !reflect.DeepEqual(result.Data, response) {
					t.Fatalf("Data changed: %#v", result.Data)
				}
				var text bytes.Buffer
				result.Text(&text)
				dec := json.NewDecoder(bytes.NewReader(text.Bytes()))
				dec.UseNumber()
				var decoded map[string]any
				if err := dec.Decode(&decoded); err != nil {
					t.Fatalf("decode text: %v (%s)", err, text.String())
				}
				var trailing any
				if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
					t.Fatalf("trailing JSON after document: %v", err)
				}
				if !reflect.DeepEqual(decoded, map[string]any(response)) {
					t.Fatalf("text JSON = %#v, want %#v", decoded, response)
				}
			})
		}
		slices.Sort(ids)
		if len(ids) == 0 {
			t.Fatal("no SourceAPICli commands registered")
		}
		must := []string{"registry.list", "gpu.group.delete", "gpu.group.rename"}
		if apimeta.ActiveChannel() == apimeta.Preview {
			must = append(must, "volume.list", "volume-template.list")
		}
		if len(ids) < len(must) {
			t.Fatalf("SourceAPICli count=%d, want at least %d (%v)", len(ids), len(must), ids)
		}
		for _, id := range must {
			if !slices.Contains(ids, id) {
				t.Fatalf("missing required SourceAPICli command %q", id)
			}
		}
		if apimeta.ActiveChannel() == apimeta.Preview && stableAPICLiCount > 0 && len(ids) <= stableAPICLiCount {
			t.Fatalf("preview SourceAPICli count=%d should exceed stable=%d", len(ids), stableAPICLiCount)
		}
		if apimeta.ActiveChannel() == apimeta.Stable {
			stableAPICLiCount = len(ids)
		}
	})
}

var stableAPICLiCount int

type stubAPIControlPlane struct {
	response apivalue.Object
}

func (s stubAPIControlPlane) Call(context.Context, string, map[string]any) (apivalue.Object, error) {
	return s.response, nil
}

func mustSkeleton(t *testing.T, catalog *apimeta.Catalog, id string) map[string]any {
	t.Helper()
	sk, ok := catalog.Skeleton(id)
	if !ok {
		t.Fatalf("no skeleton for %s", id)
	}
	filled, ok := fillFixtureValues(sk).(map[string]any)
	if !ok {
		t.Fatalf("skeleton for %s is not an object", id)
	}
	return filled
}

func fillFixtureValues(v any) any {
	switch value := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, item := range value {
			out[k] = fillFixtureValues(item)
		}
		if len(out) == 0 {
			return map[string]any{"Fixture": "fixture"}
		}
		for k, item := range out {
			if s, ok := item.(string); ok && s == "" {
				out[k] = "fixture"
			}
		}
		return out
	case []any:
		if len(value) == 0 {
			return []any{"fixture"}
		}
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = fillFixtureValues(item)
		}
		return out
	case string:
		if value == "" {
			return "fixture"
		}
		return value
	default:
		return v
	}
}
