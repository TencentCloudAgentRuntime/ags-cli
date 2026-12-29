package main

import (
	"regexp"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
)

func parserForField(m apimeta.Member, fm *apimeta.FieldMapping) string {
	if fm != nil && fm.Parser != "" {
		return fm.Parser
	}
	inputType := apimeta.ScalarFlagType(m)
	if fm != nil && len(fm.Inputs) > 0 {
		inputType = fm.Inputs[0].Type
		if inputType == "" {
			inputType = apimeta.ScalarFlagType(m)
		}
	}
	switch inputType {
	case "bool":
		return "common.default_bool"
	case "int", "int64", "integer", "uint", "uint64":
		return "common.default_int"
	case "string_array":
		return "common.default_string_array"
	case "json":
		return "common.default_json"
	default:
		return "common.default_string"
	}
}

func cobraTypeForInput(t string) string {
	switch t {
	case "string_array":
		return "stringArray"
	case "bool":
		return "bool"
	case "int", "int64", "integer":
		return "int"
	default:
		return "string"
	}
}

func exported(s string) string {
	parts := regexp.MustCompile(`[^A-Za-z0-9]+`).Split(s, -1)
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]))
		if len(p) > 1 {
			b.WriteString(p[1:])
		}
	}
	return b.String()
}
