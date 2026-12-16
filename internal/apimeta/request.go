package apimeta

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
)

// ValidateRequest checks the final wire payload against this channel's API
// contract. Presence/business constraints stay with the existing command and
// service validators; null remains compatible with SDK pointer fields.
func (s *Spec) ValidateRequest(action string, payload map[string]any) error {
	a, ok := s.Actions[action]
	return validateRequest(s.Object, action, a.Input, ok, payload)
}

// UnknownFieldError identifies the exact nested member rejected by validation.
type UnknownFieldError struct{ Object, Name, Path string }

func (e *UnknownFieldError) Error() string {
	return fmt.Sprintf("%s.%s: unknown field in current channel", e.Path, e.Name)
}

type objectLookup func(string) *Object

func validateRequest(s objectLookup, action, request string, ok bool, payload map[string]any) error {
	if !ok {
		return fmt.Errorf("action %s is absent from the current contract", action)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	return s.validateValue("object", request, value, action)
}

func (s objectLookup) validateValue(kind, member string, value any, path string) error {
	if value == nil {
		return nil
	}
	bad := func() error { return fmt.Errorf("%s: expected %s (%s)", path, kind, member) }
	switch kind {
	case "string_map":
		object, ok := value.(map[string]any)
		if !ok {
			return bad()
		}
		for name, v := range object {
			if _, ok := v.(string); !ok {
				return fmt.Errorf("%s.%s: expected string", path, name)
			}
		}
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return bad()
		}
		schema := s(member)
		if schema == nil {
			return fmt.Errorf("%s: unknown object %s", path, member)
		}
		fields := map[string]Member{}
		for _, field := range schema.Members {
			if !field.Disabled {
				fields[field.Name] = field
			}
		}
		for name, v := range object {
			field, ok := fields[name]
			if !ok {
				return &UnknownFieldError{Object: member, Name: name, Path: path}
			}
			if err := s.validateValue(field.Type, field.Member, v, path+"."+name); err != nil {
				return err
			}
		}
	case "list", "array":
		values, ok := value.([]any)
		if !ok {
			return bad()
		}
		childKind := member
		if s(member) != nil {
			childKind = "object"
		}
		for i, v := range values {
			if err := s.validateValue(childKind, member, v, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case "string", "binary":
		if _, ok := value.(string); !ok {
			return bad()
		}
	case "bool":
		if _, ok := value.(bool); !ok {
			return bad()
		}
	case "int", "int64", "uint", "uint64", "integer":
		number, ok := value.(json.Number)
		if !ok {
			return bad()
		}
		// Generated contracts use Type "int" for both wire types.
		// The member carries the signedness for fields such as Revision.
		integerKind := kind
		if member == "uint64" || member == "uint" {
			integerKind = member
		}
		if _, ok := ParseInteger(integerKind, number); !ok {
			return bad()
		}
	case "float", "double":
		if _, ok := value.(json.Number); !ok {
			return bad()
		}
	default:
		return fmt.Errorf("%s: unsupported contract type %s", path, kind)
	}
	return nil
}

// ParseInteger accepts exact JSON integers, including decimal and exponent
// notation, within the signed or unsigned 64-bit contract range.
func ParseInteger(kind string, number json.Number) (*big.Int, bool) {
	r, ok := new(big.Rat).SetString(number.String())
	if !ok || !r.IsInt() {
		return nil, false
	}
	n := r.Num()
	switch kind {
	case "uint", "uint64":
		return n, n.Sign() >= 0 && n.IsUint64()
	case "int", "int64", "integer":
		return n, n.IsInt64()
	}
	return nil, false
}
