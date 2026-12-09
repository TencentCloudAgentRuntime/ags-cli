package patch

import (
	"bytes"
	"fmt"
	"os"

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
	m := &apimeta.Mapping{}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(m); err != nil {
		return nil, fmt.Errorf("parse mapping: %w", err)
	}
	for name, a := range m.Actions {
		if a == nil {
			return nil, fmt.Errorf("mapping action %s must be an object", name)
		}
		for field, value := range a.Fields {
			if value == nil {
				return nil, fmt.Errorf("mapping %s.%s must be an object", name, field)
			}
		}
		a.Name = name
	}
	return m, nil
}
