package cmdtree

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

func TestBuildRequestFrom(t *testing.T) {
	spec := command.Spec{ID: "example", Args: []command.ArgSpec{{Name: "id", Required: true, Repeatable: true}}, Flags: []command.FlagSpec{
		{Name: "enabled", Type: command.FlagBool, Default: true, Shorthand: "e", Aliases: []string{"enable"}},
		{Name: "hidden", Hidden: true, Type: command.FlagString}, {Name: "size", Type: command.FlagInt, Default: 4},
		{Name: "data", Type: command.FlagString}, {Name: "tags", Type: command.FlagStringArray},
	}}
	args := []string{"--yes", "-x"}
	req, err := BuildRequestFrom(spec, args, nil, -1, map[string]any{"enabled": false, "data": map[string]any{"key": json.Number("9007199254740993")}, "tags": []string{"a,b", ""}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(req.Args, args) || req.Flags["enabled"].Bool || !req.ChangedFlags["enabled"] || req.ChangedFlags["size"] || req.Flags["size"].Int != 4 || !slices.Equal(req.Flags["tags"].Strings, []string{"a,b", ""}) || req.Flags["data"].String != `{"key":9007199254740993}` {
		t.Fatalf("%+v", req)
	}
	empty, err := BuildRequestFrom(spec, args, nil, -1, map[string]any{"tags": []string{""}})
	if err != nil || !slices.Equal(empty.Flags["tags"].Strings, []string{""}) || !empty.ChangedFlags["tags"] {
		t.Fatalf("lost explicit empty item: %+v %v", empty, err)
	}
	for _, flags := range []map[string]any{{"tags": []string{}}, {"e": true}, {"enable": true}, {"hidden": "x"}, {"unknown": "x"}, {"size": 0.9}, {"size": json.Number("9223372036854775808")}} {
		if _, err := BuildRequestFrom(spec, args, nil, -1, flags); err == nil {
			t.Errorf("accepted %v", flags)
		}
	}
	if _, err := BuildRequestFrom(spec, nil, nil, -1, nil); err == nil {
		t.Error("missing positional accepted")
	}
	spec.Args = append(spec.Args, command.ArgSpec{Name: "command", AfterDash: true, Repeatable: true})
	req, err = BuildRequestFrom(spec, args[:1], args, 1, map[string]any{"size": math.MaxInt})
	if err != nil || req.DashPos != 1 || !slices.Equal(req.Args, []string{"--yes", "--yes", "-x"}) || !req.Flags["enabled"].Bool || req.Flags["enabled"].Changed || req.Flags["size"].Int != math.MaxInt {
		t.Fatalf("%+v %v", req, err)
	}
}

func TestBuildRequestFromTypedFlags(t *testing.T) {
	spec := command.Spec{ID: "example", Flags: []command.FlagSpec{{Name: "count", Type: command.FlagInt}, {Name: "data"}}}
	build := func(name string, v any) (command.Request, error) {
		return BuildRequestFrom(spec, nil, nil, -1, map[string]any{name: v})
	}
	for raw, want := range map[string]int{"1e2": 100, "1.0": 1, "-0.0": 0, "-120.0e-1": -12, strconv.Itoa(math.MaxInt) + ".00": math.MaxInt, strconv.Itoa(math.MinInt): math.MinInt} {
		req, err := build("count", json.Number(raw))
		if err != nil || req.Flags["count"].Int != want {
			t.Errorf("%s: got %d, %v", raw, req.Flags["count"].Int, err)
		}
	}
	for _, raw := range []string{"", "1e", "1.5", "1.00000000000000001", "1e-1000000", "1e1000000", strconv.FormatUint(uint64(math.MaxInt)+1, 10), "-9223372036854775809"} {
		if _, err := build("count", json.Number(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, v := range []any{true, []any(nil), map[string]any(nil)} {
		if _, err := build("data", v); err == nil || !strings.Contains(err.Error(), "expected string") {
			t.Errorf("%T: %v", v, err)
		}
	}
}
