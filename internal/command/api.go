package command

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"

// APIBinding holds the original command surface and Cloud API request mapping.
type APIBinding struct {
	Spec         Spec
	Groups       []GroupSpec
	Action       string
	RequestType  string
	ResponseType string
	// Fields describes request assembly. Each field maps one TencentCloud
	// request member to one or more CLI inputs and a parser.
	Fields []apimeta.FieldSpec
	// DisableRequestFlag suppresses the generic --request JSON mode for
	// commands that do not accept an API request body.
	DisableRequestFlag bool
}

// CommandSpec returns the Spec with generated flags materialized from
// field inputs, plus the generic --request flag unless disabled.
func (d APIBinding) CommandSpec() Spec {
	spec := d.Spec
	flags := append([]FlagSpec(nil), spec.Flags...)
	for _, field := range d.Fields {
		flagCount := 0
		hasPositional := false
		for _, input := range field.Inputs {
			if input.Positional {
				hasPositional = true
			} else if input.Flag != "" {
				flagCount++
			}
		}
		required := d.DisableRequestFlag && field.Required && !hasPositional && flagCount == 1
		for _, input := range field.Inputs {
			if input.Positional || input.Flag == "" {
				continue
			}
			flags = append(flags, FlagSpec{
				Name:      input.Flag,
				Required:  required && !input.SendDefault,
				Shorthand: input.Shorthand,
				Aliases:   input.Aliases,
				Usage:     input.Usage,
				Format:    input.Format,
				Fields:    append([]string(nil), input.Fields...),
				Examples:  append([]string(nil), input.Examples...),
				Values:    append([]string(nil), input.Values...),
				Type:      input.Type,
				Default:   input.Default,
				Generated: true,
			})
		}
	}
	if !d.DisableRequestFlag && !hasFlag(flags, "request") {
		flags = append(flags, FlagSpec{
			Name:      "request",
			Usage:     "Complete request body as JSON, @file, or - for stdin",
			Type:      FlagString,
			Generated: true,
		})
	}
	spec.Flags = flags
	return spec
}

func hasFlag(flags []FlagSpec, name string) bool {
	for _, flag := range flags {
		if flag.Name == name {
			return true
		}
		for _, alias := range flag.Aliases {
			if alias == name {
				return true
			}
		}
	}
	return false
}
