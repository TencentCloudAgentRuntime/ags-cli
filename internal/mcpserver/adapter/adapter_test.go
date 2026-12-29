package adapter

import (
	"encoding/json"
	"math"
	"strconv"
	"testing"

	js "github.com/google/jsonschema-go/jsonschema"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestDecodeNumbers(t *testing.T) {
	schema := object()
	schema.Properties["offset"] = &js.Schema{Type: "integer"}
	schema.Properties["value"] = &js.Schema{Type: "number"}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	p := Plan{schema: resolved}
	for raw, want := range map[string]int{"1.0": 1, "1e0": 1, "1e2": 100, "-0.0": 0, "1200e-2": 12, "-0.10E+2": -10, strconv.Itoa(math.MaxInt) + ".00": math.MaxInt, strconv.Itoa(math.MinInt): math.MinInt} {
		got, err := p.decode(json.RawMessage(`{"offset":` + raw + `,"value":1.5}`))
		if err != nil || got["offset"] != want || got["value"] != 1.5 {
			t.Errorf("%s: %v, %v", raw, got, err)
		}
	}
	for _, raw := range []string{`{"offset":1.5}`, `{"offset":1.00000000000000000000000001}`, `{"offset":9223372036854775808}`, `{"offset":-9223372036854775809}`, `{"offset":1e1000000}`, `{"offset":1e9999999999}`, `{"value":1e309}`, `{"value":NaN}`} {
		if got, err := p.decode(json.RawMessage(raw)); err == nil {
			t.Errorf("accepted %s: %v", raw, got)
		}
	}
}

func TestDecodeNestedNumbers(t *testing.T) {
	schema := object()
	schema.Properties["items"] = &js.Schema{Type: "array", Items: &js.Schema{Type: "object", Properties: map[string]*js.Schema{"name": {Type: "string"}}}}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	p := Plan{schema: resolved}
	for _, raw := range []string{`{"items":[{"name":42}]}`, `{"items":[{"values":[1e309]}]}`} {
		if _, err := p.decode(json.RawMessage(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	got, err := p.decode(json.RawMessage(`{"items":[{"values":[9223372036854775809,1.00000000000000001,1e-1000000]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	values := got["items"].([]any)[0].(map[string]any)["values"].([]any)
	if values[0] != json.Number("9223372036854775809") || values[1] != json.Number("1.00000000000000001") || values[2] != json.Number("1e-1000000") {
		t.Fatalf("wrong numeric types: %#v", values)
	}
}

func TestDecodeMultipleEmptyArrays(t *testing.T) {
	omitted := apicli.FilterFlag("Omitted")
	omitted.Name = "stream" // Project excludes this flag from the tool schema.
	p, err := Project(command.Def{Spec: command.Spec{
		ID: "example", Flags: []command.FlagSpec{omitted, apicli.TagFlag("Tags"), apicli.FilterFlag("Filter")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for raw, want := range map[string]string{
		`{"filter":[],"tags":[]}`:                "INVALID_TAG",
		`{"filter":[],"tags":[],"unknown":true}`: "INVALID_USAGE",
		`{"stream":[],"tags":[]}`:                "INVALID_USAGE",
	} {
		_, err := p.decode(json.RawMessage(raw))
		if cliErr, ok := err.(*output.CLIError); !ok || cliErr.Failure.Code != want {
			t.Errorf("%s: got %v, want %s", raw, err, want)
		}
	}
}
