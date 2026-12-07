package apivalue

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"
)

type nestedStruct struct {
	Name  string
	Count int64
}

func TestDecodeFastPaths(t *testing.T) {
	t.Run("object", func(t *testing.T) {
		source := Object{"Name": "value", "Nested": map[string]any{"Inner": json.Number("42")}}
		decoded, err := Decode(source)
		if err != nil {
			t.Fatalf("Decode returned error: %v", err)
		}
		if decoded.String("Name") != "value" {
			t.Fatalf("decoded = %#v", decoded)
		}
		if decoded.Int64("Missing") != 0 {
			t.Fatalf("unexpected int64 value")
		}
		// Mutation isolation: the clone must not alias the source map.
		decoded["Name"] = "changed"
		if source.String("Name") != "value" {
			t.Fatalf("Decode aliased the source map: %#v", source)
		}
	})

	t.Run("nil object", func(t *testing.T) {
		var source Object
		if decoded, err := Decode(source); decoded != nil || err != nil {
			t.Fatalf("decoded = %#v, error = %v; want nil, nil", decoded, err)
		}
	})

	t.Run("map", func(t *testing.T) {
		source := map[string]any{"Name": "value"}
		decoded, err := Decode(source)
		if err != nil {
			t.Fatalf("Decode returned error: %v", err)
		}
		if decoded.String("Name") != "value" {
			t.Fatalf("decoded = %#v", decoded)
		}
		decoded["Name"] = "changed"
		if source["Name"] != "value" {
			t.Fatalf("Decode aliased the source map: %#v", source)
		}
	})

	t.Run("nil map", func(t *testing.T) {
		var source map[string]any
		if _, err := Decode(source); err == nil || err.Error() != "missing API object" {
			t.Fatalf("error = %v, want missing API object", err)
		}
		if _, err := Decode(nil); err == nil || err.Error() != "missing API object" {
			t.Fatalf("error = %v, want missing API object", err)
		}
	})

	t.Run("struct fallback preserves numbers", func(t *testing.T) {
		decoded, err := Decode(nestedStruct{Name: "value", Count: 7})
		if err != nil {
			t.Fatalf("Decode returned error: %v", err)
		}
		if decoded.String("Name") != "value" || decoded.Int64("Count") != 7 {
			t.Fatalf("decoded = %#v", decoded)
		}
		if _, ok := decoded["Count"].(json.Number); !ok {
			t.Fatalf("Count = %T, want json.Number", decoded["Count"])
		}
	})

	t.Run("non-object fails", func(t *testing.T) {
		if _, err := Decode([]any{1}); err == nil {
			t.Fatal("Decode accepted an array")
		}
	})
}

func TestCanonicalObjectsDoNotAliasNestedValues(t *testing.T) {
	for name, decode := range map[string]func(map[string]any) (Object, error){
		"Decode": func(m map[string]any) (Object, error) { return Decode(m) },
		"Object map": func(m map[string]any) (Object, error) {
			return Object{"nested": m}.Object("nested"), nil
		},
		"Object typed": func(m map[string]any) (Object, error) {
			return Object{"nested": Object(m)}.Object("nested"), nil
		},
		"ReadObjects": func(m map[string]any) (Object, error) {
			items, err := Object{"items": []any{m}}.ReadObjects("items")
			if err != nil {
				return nil, err
			}
			return items[0], nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			inner := map[string]any{"name": "value"}
			slice := []any{inner, "original"}
			result, err := decode(map[string]any{"nested": map[string]any{"slice": slice}})
			if err != nil {
				t.Fatal(err)
			}
			resultSlice := result["nested"].(map[string]any)["slice"].([]any)
			resultSlice[0].(map[string]any)["name"] = "changed"
			resultSlice[1] = "changed"
			if inner["name"] != "value" || slice[1] != "original" {
				t.Fatalf("source was changed: %#v", slice)
			}
		})
	}
}

func TestDecodeNormalizesNonCanonicalJSON(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source map[string]any
		want   Object
	}{
		{"empty number", map[string]any{"n": json.Number("")}, Object{"n": json.Number("0")}},
		{"typed nil map", map[string]any{"m": map[string]any(nil)}, Object{"m": nil}},
		{"typed nil slice", map[string]any{"s": []any(nil)}, Object{"s": nil}},
		{"invalid UTF-8 key", map[string]any{"\xff": "value"}, Object{"\ufffd": "value"}},
		{"invalid UTF-8 value", map[string]any{"text": "\xff"}, Object{"text": "\ufffd"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := Decode(tc.source); err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Decode = %#v, %v; want %#v", got, err, tc.want)
			}
		})
	}
	if _, err := Decode(map[string]any{"invalid": json.Number("01")}); err == nil {
		t.Fatal("Decode accepted json.Number(\"01\")")
	}

	cycle := make(map[string]any)
	cycle["self"] = cycle
	if _, err := Decode(cycle); err == nil {
		t.Fatal("Decode accepted a cyclic map")
	}
}

func TestIsValidJSONNumber(t *testing.T) {
	for _, valid := range []string{"0", "-0", "42", "-42.05", "0.5", "1e-9", "-9E+00", "1e999"} {
		if !isValidJSONNumber(valid) {
			t.Errorf("rejected valid number %q", valid)
		}
	}
	for _, invalid := range []string{"", "-", "01", "-01", "1.", ".5", "1e", "1e-", "+1", "NaN", "1x", "1e1.0", "0 1"} {
		if isValidJSONNumber(invalid) {
			t.Errorf("accepted invalid number %q", invalid)
		}
	}
}

func TestObjectAccessor(t *testing.T) {
	source := Object{
		"Object":    Object{"Name": "object"},
		"Map":       map[string]any{"Name": "map"},
		"NilMap":    map[string]any(nil),
		"NilObject": Object(nil),
		"Struct":    nestedStruct{Name: "struct"},
		"Scalar":    "text",
	}

	fromObject := source.Object("Object")
	if fromObject.String("Name") != "object" {
		t.Fatalf("Object = %#v", fromObject)
	}
	fromObject["Name"] = "changed"
	if source.Object("Object").String("Name") != "object" {
		t.Fatal("Object accessor aliased the nested object")
	}

	if got := source.Object("Map").String("Name"); got != "map" {
		t.Fatalf("Map = %q", got)
	}
	if got := source.Object("NilMap"); got != nil {
		t.Fatalf("NilMap = %#v", got)
	}
	if got := source.Object("NilObject"); got != nil {
		t.Fatalf("NilObject = %#v", got)
	}
	if got := source.Object("Struct").String("Name"); got != "struct" {
		t.Fatalf("Struct = %q", got)
	}
	if got := source.Object("Scalar"); got != nil {
		t.Fatalf("Scalar = %#v", got)
	}
	if got := source.Object("Missing"); got != nil {
		t.Fatalf("Missing = %#v", got)
	}
}

func TestReadObjects(t *testing.T) {
	t.Run("missing is empty", func(t *testing.T) {
		result, err := Object{}.ReadObjects("Items")
		if err != nil || result != nil {
			t.Fatalf("result = %#v, error = %v", result, err)
		}
	})

	t.Run("object slice", func(t *testing.T) {
		source := Object{"Items": []Object{{"Name": "a"}, {"Name": "b"}}}
		result, err := source.ReadObjects("Items")
		if err != nil || len(result) != 2 || result[1].String("Name") != "b" {
			t.Fatalf("result = %#v, error = %v", result, err)
		}
		result[0]["Name"] = "changed"
		if source.Objects("Items")[0].String("Name") != "a" {
			t.Fatal("ReadObjects aliased the source slice elements")
		}
	})

	t.Run("nil object slice is empty", func(t *testing.T) {
		var items []Object
		result, err := Object{"Items": items}.ReadObjects("Items")
		if err != nil || result != nil {
			t.Fatalf("result = %#v, error = %v", result, err)
		}
	})

	t.Run("nil object element", func(t *testing.T) {
		source := Object{"Items": []Object{{"Name": "a"}, nil}}
		if _, err := source.ReadObjects("Items"); err == nil || !strings.Contains(err.Error(), "Items[1]: null resource") {
			t.Fatalf("error = %v, want null resource", err)
		}
	})

	t.Run("map slice", func(t *testing.T) {
		source := Object{"Items": []map[string]any{{"Name": "a"}}}
		result, err := source.ReadObjects("Items")
		if err != nil || len(result) != 1 || result[0].String("Name") != "a" {
			t.Fatalf("result = %#v, error = %v", result, err)
		}
	})

	t.Run("nil map element", func(t *testing.T) {
		source := Object{"Items": []map[string]any{{"Name": "a"}, nil}}
		if _, err := source.ReadObjects("Items"); err == nil || !strings.Contains(err.Error(), "Items[1]: null resource") {
			t.Fatalf("error = %v, want null resource", err)
		}
	})

	t.Run("any slice with maps", func(t *testing.T) {
		source := Object{"Items": []any{
			map[string]any{"Name": "a", "Count": json.Number("3")},
			Object{"Name": "b"},
		}}
		result, err := source.ReadObjects("Items")
		if err != nil || len(result) != 2 {
			t.Fatalf("result = %#v, error = %v", result, err)
		}
		if result[0].Int64("Count") != 3 || result[1].String("Name") != "b" {
			t.Fatalf("result = %#v", result)
		}
	})

	t.Run("any slice nil element", func(t *testing.T) {
		source := Object{"Items": []any{map[string]any{"Name": "a"}, nil}}
		if _, err := source.ReadObjects("Items"); err == nil || !strings.Contains(err.Error(), "Items[1]: null resource") {
			t.Fatalf("error = %v, want null resource", err)
		}
	})

	t.Run("any slice scalar element", func(t *testing.T) {
		source := Object{"Items": []any{"scalar"}}
		if _, err := source.ReadObjects("Items"); err == nil || !strings.Contains(err.Error(), "invalid Items array") {
			t.Fatalf("error = %v, want invalid array", err)
		}
	})

	t.Run("non-array field", func(t *testing.T) {
		for _, value := range []any{"text", 3} {
			source := Object{"Items": value}
			if _, err := source.ReadObjects("Items"); err == nil || !strings.Contains(err.Error(), "invalid Items array") {
				t.Fatalf("value %#v: error = %v, want invalid array", value, err)
			}
		}
	})

	t.Run("nil pointer slice element", func(t *testing.T) {
		type resource struct{ Name string }
		source := Object{"Items": []*resource{nil}}
		if _, err := source.ReadObjects("Items"); err == nil || !strings.Contains(err.Error(), "null resource") {
			t.Fatalf("error = %v, want null resource", err)
		}
	})

	t.Run("struct slice fallback", func(t *testing.T) {
		source := Object{"Items": []nestedStruct{{Name: "a", Count: 2}, {Name: "b"}}}
		result, err := source.ReadObjects("Items")
		if err != nil || len(result) != 2 {
			t.Fatalf("result = %#v, error = %v", result, err)
		}
		if result[0].String("Name") != "a" || result[0].Int64("Count") != 2 {
			t.Fatalf("result = %#v", result)
		}
		if _, ok := result[0]["Count"].(json.Number); !ok {
			t.Fatalf("Count = %T, want json.Number", result[0]["Count"])
		}
	})

	t.Run("non-canonical map normalizes Go ints and typed slices", func(t *testing.T) {
		got, err := Decode(map[string]any{
			"Offset":  10,
			"Filters": []map[string]any{{"Name": "Source", "Values": []string{"a"}}},
		})
		if err != nil {
			t.Fatalf("Decode returned error: %v", err)
		}
		if n, ok := got["Offset"].(json.Number); !ok || n != "10" {
			t.Fatalf("Offset = %#v (%T), want json.Number(\"10\")", got["Offset"], got["Offset"])
		}
		filters, ok := got["Filters"].([]any)
		if !ok || len(filters) != 1 {
			t.Fatalf("Filters = %#v (%T), want []any of len 1", got["Filters"], got["Filters"])
		}
	})
}

func TestObjectsIsBestEffort(t *testing.T) {
	source := Object{
		"Good": []any{map[string]any{"Name": "a"}},
		"Bad":  []any{"scalar"},
	}
	if got := source.Objects("Good"); len(got) != 1 || got[0].String("Name") != "a" {
		t.Fatalf("Objects(Good) = %#v", got)
	}
	if got := source.Objects("Bad"); got != nil {
		t.Fatalf("Objects(Bad) = %#v", got)
	}
}

func TestReadObjectsNormalizesEachSliceType(t *testing.T) {
	item := Object{"count": 42, "nested": Object{"value": 7}}
	want := []Object{{"count": json.Number("42"), "nested": map[string]any{"value": json.Number("7")}}}
	for _, items := range []any{[]Object{item}, []map[string]any{item}, []any{item}, []any{map[string]any(item)}} {
		got, err := Object{"items": items}.ReadObjects("items")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("ReadObjects(%T) = %#v, %v; want %#v", items, got, err, want)
		}
	}

	invalid := Object{"count": json.Number("01")}
	if _, err := (Object{"items": []Object{invalid}}).ReadObjects("items"); err == nil {
		t.Fatal("ReadObjects accepted json.Number(\"01\") in an Object")
	}
}

func fastPathObject() Object {
	return Object{
		"SandboxInstanceSet": []any{
			map[string]any{"InstanceId": "ins-1", "Status": "RUNNING", "Cpu": json.Number("4")},
			map[string]any{"InstanceId": "ins-2", "Status": "STOPPED", "Cpu": json.Number("2")},
		},
	}
}

func BenchmarkDecodeFastPath(b *testing.B) {
	benchmarkDecode(b, Decode)
}

func BenchmarkDecodeJSONBaseline(b *testing.B) {
	benchmarkDecode(b, baselineDecode)
}

func benchmarkDecode(b *testing.B, decode func(any) (Object, error)) {
	source := map[string]any{"Name": "value", "Count": json.Number("3")}
	b.ReportAllocs()
	for b.Loop() {
		if result, err := decode(source); err != nil || result.String("Name") != "value" {
			b.Fatalf("result = %#v, error = %v", result, err)
		}
	}
}

func BenchmarkObjectFastPath(b *testing.B) {
	benchmarkObject(b, Object.Object)
}

func BenchmarkObjectJSONBaseline(b *testing.B) {
	benchmarkObject(b, func(o Object, name string) Object {
		value, err := baselineDecode(o[name])
		if err != nil {
			return nil
		}
		return value
	})
}

func benchmarkObject(b *testing.B, object func(Object, string) Object) {
	source := Object{"Object": Object{"Name": "value"}, "Map": map[string]any{"Name": "value"}}
	for _, name := range []string{"Object", "Map"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if object(source, name).String("Name") != "value" {
					b.Fatal("unexpected value")
				}
			}
		})
	}
}

func BenchmarkReadObjectsFastPath(b *testing.B) {
	benchmarkReadObjects(b, Object.ReadObjects)
}

func BenchmarkReadObjectsJSONBaseline(b *testing.B) {
	benchmarkReadObjects(b, baselineReadObjects)
}

func benchmarkReadObjects(b *testing.B, readObjects func(Object, string) ([]Object, error)) {
	source := fastPathObject()
	b.ReportAllocs()
	for b.Loop() {
		result, err := readObjects(source, "SandboxInstanceSet")
		if err != nil || len(result) != 2 {
			b.Fatalf("result = %#v, error = %v", result, err)
		}
	}
}

// These baseline functions mirror the pre-optimization implementations,
// including the shallow copy when Decode receives an Object.
func baselineDecode(value any) (Object, error) {
	if v, ok := value.(Object); ok {
		return maps.Clone(v), nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var obj Object
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&obj); err != nil {
		return nil, fmt.Errorf("invalid API object: %w", err)
	}
	if obj == nil {
		return nil, fmt.Errorf("missing API object")
	}
	return obj, nil
}

func baselineReadObjects(o Object, name string) ([]Object, error) {
	raw, err := json.Marshal(o[name])
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", name, err)
	}
	var result []Object
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("invalid %s array: %w", name, err)
	}
	for i, item := range result {
		if item == nil {
			return nil, fmt.Errorf("invalid %s[%d]: null resource", name, i)
		}
	}
	return result, nil
}
