package apimeta

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

// Help is the English help text model for generated Cloud API commands.
type Help struct {
	APIVersion     string                 `json:"api_version"`
	Commands       map[string]CommandHelp `json:"commands"`
	MigrationHints map[string]string      `json:"migration_hints,omitempty"`
}

// CommandHelp is the human-authored help text for one generated command.
type CommandHelp struct {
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

// ParseHelp parses raw help.json bytes.
func ParseHelp(data []byte) (*Help, error) {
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
