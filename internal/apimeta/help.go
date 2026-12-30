package apimeta

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
)

// Help is the English help text model for generated Cloud API commands.
type Help struct {
	APIVersion     string                 `json:"api_version"`
	Groups         map[string]GroupHelp   `json:"groups,omitempty"`
	Args           map[string]string      `json:"args,omitempty"`
	Commands       map[string]CommandHelp `json:"commands"`
	MigrationHints map[string]string      `json:"migration_hints,omitempty"`
}

// GroupHelp describes an intermediate group of generated commands.
type GroupHelp struct {
	Short    string   `json:"short,omitempty"`
	Long     string   `json:"long,omitempty"`
	Examples []string `json:"examples,omitempty"`
}

// CommandHelp is the human-authored help text for one generated command.
type CommandHelp struct {
	Output            string               `json:"output,omitempty"`
	Short             string               `json:"short,omitempty"`
	Long              string               `json:"long,omitempty"`
	PreserveFlagOrder bool                 `json:"preserve_flag_order,omitempty"`
	Examples          []string             `json:"examples,omitempty"`
	Fields            map[string]FieldHelp `json:"fields,omitempty"`
}

// FieldHelp is the help text attached to one API request field.
type FieldHelp struct {
	Description  string               `json:"description,omitempty"`
	RequiredHint string               `json:"required_hint,omitempty"`
	Inputs       map[string]InputHelp `json:"inputs,omitempty"`
}

// InputHelp is the help text attached to one generated flag or argument.
type InputHelp struct {
	Usage    string   `json:"usage,omitempty"`
	Format   string   `json:"format,omitempty"`
	Fields   []string `json:"fields,omitempty"`
	Examples []string `json:"examples,omitempty"`
	Values   []string `json:"values,omitempty"`
}

// LoadHelp reads a help.json file from disk.
func LoadHelp(path string) (*Help, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read help: %w", err)
	}
	return ParseHelp(data)
}

// ValidateMetadataValue rejects explicit nulls in untyped mapping and help
// documents. Omitted optional keys are valid. The API spec allows nulls.
func ValidateMetadataValue(path string, value any) error {
	switch v := value.(type) {
	case nil:
		return fmt.Errorf("%s must not be null", path)
	case map[string]any:
		for _, key := range sortedMetadataKeys(v) {
			if err := ValidateMetadataValue(path+"."+key, v[key]); err != nil {
				return err
			}
		}
	case []any:
		for i, child := range v {
			if err := ValidateMetadataValue(fmt.Sprintf("%s[%d]", path, i), child); err != nil {
				return err
			}
		}
	}
	return nil
}

func sortedMetadataKeys(obj map[string]any) []string {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// ValidateExactJSONKeys enforces exact case-sensitive struct field names before
// encoding/json runs its case-insensitive field matcher.
func ValidateExactJSONKeys(path string, value any, typ reflect.Type) error {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch typ.Kind() {
	case reflect.Struct:
		obj, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		fields := make(map[string]reflect.Type, typ.NumField())
		for i := range typ.NumField() {
			f := typ.Field(i)
			tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if tag == "" || tag == "-" {
				continue
			}
			fields[tag] = f.Type
		}
		for _, k := range sortedMetadataKeys(obj) {
			ft, ok := fields[k]
			next := k
			if path != "" {
				next = path + "." + k
			}
			if !ok {
				return fmt.Errorf("unknown field %q at %s", k, next)
			}
			if err := ValidateExactJSONKeys(next, obj[k], ft); err != nil {
				return err
			}
		}
	case reflect.Map:
		obj, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		for _, k := range sortedMetadataKeys(obj) {
			next := k
			if path != "" {
				next = path + "." + k
			}
			if err := ValidateExactJSONKeys(next, obj[k], typ.Elem()); err != nil {
				return err
			}
		}
	case reflect.Slice:
		arr, ok := value.([]any)
		if !ok {
			return nil
		}
		for i, item := range arr {
			if err := ValidateExactJSONKeys(fmt.Sprintf("%s[%d]", path, i), item, typ.Elem()); err != nil {
				return err
			}
		}
	}
	return nil
}

// ParseHelp parses raw help.json bytes.
func ParseHelp(data []byte) (*Help, error) {
	// encoding/json silently converts null map and slice entries to zero values
	// and matches struct fields case-insensitively. Validate the untyped tree
	// before typed decoding.
	var declared any
	if err := json.Unmarshal(data, &declared); err != nil {
		return nil, fmt.Errorf("parse help: %w", err)
	}
	if err := ValidateMetadataValue("help", declared); err != nil {
		return nil, err
	}
	if err := ValidateExactJSONKeys("help", declared, reflect.TypeFor[Help]()); err != nil {
		return nil, fmt.Errorf("parse help: %w", err)
	}
	h := &Help{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(h); err != nil {
		return nil, fmt.Errorf("parse help: %w", err)
	}
	if h.Commands == nil {
		h.Commands = map[string]CommandHelp{}
	}
	return h, nil
}

// Input resolves the final usage from the selected disk contract. No generated
// metadata participates in generation, including when a help entry is missing.
func (h *Help) Input(id string, member Member, flag string) InputHelp {
	field := h.Commands[id].Fields[member.Name]
	input := field.Inputs[flag]
	if input.Usage == "" {
		input.Usage = field.Description
	}
	if input.Usage == "" {
		input.Usage = stripTags(member.Document)
	}
	return input
}
