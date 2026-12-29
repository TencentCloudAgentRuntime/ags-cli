package patch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"

	"go.yaml.in/yaml/v3"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
)

// LoadMapping reads a mapping.yaml file from disk.
func LoadMapping(path string) (*apimeta.Mapping, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read mapping: %w", err)
	}
	return ParseMapping(data)
}

// ParseMapping parses raw mapping.yaml bytes.
func ParseMapping(data []byte) (*apimeta.Mapping, error) {
	encoded, err := mappingYAMLToJSON(data)
	if err != nil {
		return nil, err
	}
	return ParseMappingJSON(encoded)
}

func mappingYAMLToJSON(data []byte) ([]byte, error) {
	// yaml.v3 folds literal NEL into a space even in double-quoted strings.
	// Escaped NEL survives this decode and is checked by mapping validation.
	if bytes.ContainsRune(data, '\u0085') {
		return nil, fmt.Errorf("mapping YAML contains a literal U+0085 line break")
	}
	var raw any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("decode mapping: %w", err)
	}
	if _, ok := raw.(map[string]any); !ok {
		return nil, fmt.Errorf("mapping must be an object with string keys")
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("mapping must use JSON-compatible string keys: %w", err)
	}
	return encoded, nil
}

// ParseMappingJSON parses an effective mapping without reinterpreting JSON as YAML.
func ParseMappingJSON(data []byte) (*apimeta.Mapping, error) {
	// decodePatchDocument checks the entire input (including trailing tokens)
	// and uses json.Number. Inspect explicit nulls before typed decoding.
	doc, err := decodePatchDocument(data)
	if err != nil {
		return nil, fmt.Errorf("parse mapping: %w", err)
	}
	raw, ok := doc.root.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("mapping must be an object")
	}
	if err := apimeta.ValidateMetadataValue("", raw); err != nil {
		return nil, fmt.Errorf("mapping%w", err)
	}
	if err := apimeta.ValidateExactJSONKeys("", raw, reflect.TypeFor[apimeta.Mapping]()); err != nil {
		return nil, fmt.Errorf("parse mapping: %w", err)
	}

	m := &apimeta.Mapping{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(m); err != nil {
		return nil, fmt.Errorf("parse mapping: %w", err)
	}
	actions, _ := raw["actions"].(map[string]any)
	for name, a := range m.Actions {
		if a.Status == apimeta.StatusRawOnly || a.Status == apimeta.StatusDeferredOnly {
			declared, _ := actions[name].(map[string]any)
			for _, key := range []string{"effects", "aliases", "use"} {
				if _, ok := declared[key]; ok {
					return nil, fmt.Errorf("[UNEXPECTED_METADATA] %s: status=%s must not declare %s", name, a.Status, key)
				}
			}
		}
		a.Name = name
	}
	return m, nil
}
