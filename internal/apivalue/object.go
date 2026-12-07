// Package apivalue provides SDK-independent views of control-plane JSON.
package apivalue

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"unicode/utf8"
)

// Object retains the complete wire object, including fields unknown to the SDK.
type Object map[string]any

// Project is only for existing presentation adapters. The original Object must
// remain the authoritative result; never return the projection as wire data.
func Project(value, target any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

// Extend retains existing scalar normalization and preserves new or structured
// wire fields, including nested members missing from a presentation SDK model.
func Extend(normalized map[string]any, value any) map[string]any {
	raw, err := Decode(value)
	if err != nil {
		return normalized
	}
	for name, value := range raw {
		_, exists := normalized[name]
		switch value.(type) {
		case map[string]any, []any:
			normalized[name] = value
		default:
			if !exists {
				normalized[name] = value
			}
		}
	}
	return normalized
}

func Decode(value any) (Object, error) {
	switch v := value.(type) {
	case Object:
		return maps.Clone(v), nil
	case map[string]any:
		if isCanonicalJSONMap(v, canonicalDepthLimit) {
			return cloneCanonicalMap(v), nil
		}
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

func (o Object) String(name string) string { value, _ := o[name].(string); return value }
func (o Object) Object(name string) Object {
	if value, ok := o[name].(Object); ok && isCanonicalJSONMap(value, canonicalDepthLimit) {
		return cloneCanonicalMap(value)
	}
	value, err := Decode(o[name])
	if err != nil {
		return nil
	}
	return value
}

// Objects is a best-effort accessor for presentation and optional metadata.
func (o Object) Objects(name string) []Object {
	result, _ := o.ReadObjects(name)
	return result
}

// ReadObjects validates a resource list before it is used as a successful result.
// Missing/null lists retain the SDK's empty-list behavior; malformed members do not.
func (o Object) ReadObjects(name string) ([]Object, error) {
	var objects []Object
	var canonical bool
	switch value := o[name].(type) {
	case nil:
		return nil, nil
	case []Object:
		objects, canonical = cloneCanonicalObjects(value)
	case []map[string]any:
		objects, canonical = cloneCanonicalObjects(value)
	case []any:
		objects, canonical = cloneCanonicalObjects(value)
	}
	if canonical {
		return objects, nil
	}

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

func (o Object) Int64(name string) int64 {
	switch value := o[name].(type) {
	case json.Number:
		n, _ := value.Int64()
		return n
	case float64:
		return int64(value)
	case int64:
		return value
	case uint64:
		return int64(value)
	case int:
		return int64(value)
	}
	return 0
}
func (o Object) Display(name string) string {
	value := o[name]
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	if b, ok := value.(bool); ok {
		return strconv.FormatBool(b)
	}
	raw, _ := json.Marshal(value)
	return string(raw)
}

// ExtendResponse preserves fields outside an explicitly normalized wire surface.
func ExtendResponse(normalized map[string]any, response Object, consumed ...string) map[string]any {
	response = maps.Clone(response)
	for _, name := range consumed {
		delete(response, name)
	}
	for name, value := range response {
		if _, exists := normalized[name]; !exists {
			normalized[name] = value
		}
	}
	return normalized
}

// Bound the fast path's recursion so that cycles and deeply nested values
// fall back to encoding/json's own validation.
const canonicalDepthLimit = 100

func isCanonicalJSONMap(m map[string]any, depth int) bool {
	if m == nil || depth == 0 {
		return false
	}
	for key, value := range m {
		if !utf8.ValidString(key) || !isCanonicalJSONValue(value, depth-1) {
			return false
		}
	}
	return true
}

func isCanonicalJSONValue(v any, depth int) bool {
	switch value := v.(type) {
	case nil, bool:
		return true
	case string:
		return utf8.ValidString(value)
	case json.Number:
		return isValidJSONNumber(string(value))
	case map[string]any:
		return isCanonicalJSONMap(value, depth)
	case []any:
		if value == nil || depth == 0 {
			return false
		}
		for _, elem := range value {
			if !isCanonicalJSONValue(elem, depth-1) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// isValidJSONNumber recognizes the RFC 8259 number grammar without converting
// the number, preserving the precision and spelling of valid json.Number values.
func isValidJSONNumber(s string) bool {
	if len(s) > 0 && s[0] == '-' {
		s = s[1:]
	}
	if len(s) == 0 {
		return false
	}
	if s[0] == '0' {
		s = s[1:]
	} else {
		i := jsonDigits(s)
		if i == 0 {
			return false
		}
		s = s[i:]
	}
	if len(s) > 0 && s[0] == '.' {
		s = s[1:]
		i := jsonDigits(s)
		if i == 0 {
			return false
		}
		s = s[i:]
	}
	if len(s) > 0 && (s[0] == 'e' || s[0] == 'E') {
		s = s[1:]
		if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
			s = s[1:]
		}
		i := jsonDigits(s)
		if i == 0 {
			return false
		}
		s = s[i:]
	}
	return len(s) == 0
}

func jsonDigits(s string) int {
	i := 0
	for i < len(s) && '0' <= s[i] && s[i] <= '9' {
		i++
	}
	return i
}

func cloneCanonicalMap(m map[string]any) Object {
	cloned := maps.Clone(Object(m))
	for key, value := range cloned {
		cloned[key] = cloneCanonicalValue(value)
	}
	return cloned
}

func cloneCanonicalValue(v any) any {
	switch value := v.(type) {
	case map[string]any:
		return map[string]any(cloneCanonicalMap(value))
	case []any:
		cloned := make([]any, len(value))
		for i, elem := range value {
			cloned[i] = cloneCanonicalValue(elem)
		}
		return cloned
	default:
		return v
	}
}

func cloneCanonicalObjects[T any](items []T) ([]Object, bool) {
	if items == nil {
		return nil, true
	}
	result := make([]Object, len(items))
	for i, item := range items {
		var m map[string]any
		switch value := any(item).(type) {
		case Object:
			m = value
		case map[string]any:
			m = value
		}
		if !isCanonicalJSONMap(m, canonicalDepthLimit) {
			return nil, false
		}
		result[i] = cloneCanonicalMap(m)
	}
	return result, true
}
