// Package cmdschema derives public input metadata from final descriptors.
package cmdschema

import (
	"fmt"
	"slices"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	requestio "github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
)

// clientTokenProperty is the request member that makes a mutation safely
// retryable; see AcceptsClientToken.
const clientTokenProperty = "ClientToken"

func cliFlag(name string) *string { return &name }

// CommandSchema describes a command's interface for machine consumption.
type CommandSchema struct {
	Name         string   `json:"Name"`
	Kind         string   `json:"Kind,omitempty"`
	ResolvedFrom string   `json:"ResolvedFrom,omitempty"`
	Summary      string   `json:"Summary"`
	Aliases      []string `json:"Aliases,omitempty"`
	Subcommands  []string `json:"Subcommands,omitempty"`

	Mutation                   bool `json:"Mutation"`
	CreatesResource            bool `json:"CreatesResource"`
	ConditionalCreatesResource bool `json:"ConditionalCreatesResource,omitempty"`

	Idempotency     string         `json:"Idempotency"`
	SupportsDryRun  bool           `json:"SupportsDryRun"`
	Interactive     bool           `json:"Interactive"`
	RequiresAuth    bool           `json:"RequiresAuth"`
	SupportsJson    bool           `json:"SupportsJson"`
	SupportsNdjson  bool           `json:"SupportsNdjson"`
	SupportsJq      bool           `json:"SupportsJq"`
	SupportsRequest bool           `json:"SupportsRequest"`
	RequestSchema   *RequestSchema `json:"RequestSchema"`
	Args            []ArgSchema    `json:"Args,omitempty"`
	Flags           []FlagSchema   `json:"Flags,omitempty"`
	Examples        []string       `json:"Examples,omitempty"`
	Output          string         `json:"Output,omitempty"`
	Failures        []string       `json:"Failures,omitempty"`

	AggregatesCloudFailures bool `json:"-"`
}

// RequestSchema describes the --request JSON schema.
type RequestSchema struct {
	Type                 string                    `json:"Type"`
	AdditionalProperties bool                      `json:"AdditionalProperties"`
	Required             []string                  `json:"Required,omitempty"`
	AnyOf                []RequirementSchema       `json:"AnyOf,omitempty"`
	Properties           map[string]PropertySchema `json:"Properties,omitempty"`
}

// RequirementSchema models a JSON-schema anyOf requirement entry for generated
// request schemas.
type RequirementSchema struct {
	Required []string `json:"Required,omitempty"`
}

// PropertySchema describes a property in a request schema.
type PropertySchema struct {
	Type    string   `json:"Type"`
	Minimum *int     `json:"Minimum,omitempty"`
	Values  []string `json:"Values,omitempty"`
	CliFlag *string  `json:"CliFlag"`
	Aliases []string `json:"Aliases,omitempty"`
}

// ArgSchema describes a positional argument.
type ArgSchema struct {
	Name      string `json:"Name"`
	Type      string `json:"Type"`
	Required  bool   `json:"Required"`
	Variadic  bool   `json:"Variadic,omitempty"`
	AfterDash bool   `json:"AfterDash,omitempty"`
}

// FlagSchema describes a flag.
type FlagSchema struct {
	Name             string   `json:"Name"`
	Shorthand        string   `json:"Shorthand,omitempty"`
	Type             string   `json:"Type"`
	Required         bool     `json:"Required,omitempty"`
	Description      string   `json:"Description,omitempty"`
	Format           string   `json:"Format,omitempty"`
	Fields           []string `json:"Fields,omitempty"`
	Default          string   `json:"Default,omitempty"`
	Examples         []string `json:"Examples,omitempty"`
	Values           []string `json:"Values,omitempty"`
	IncompatibleWith []string `json:"IncompatibleWith,omitempty"`
	AllowsOutput     []string `json:"AllowsOutput,omitempty"`
}

func FromDef(desc command.Def) CommandSchema {
	spec := desc.Spec
	mutation, createsResource := schemaEffects(spec.Output.Effects)
	conditionalMutation, conditionalCreate := schemaEffects(spec.Output.ConditionalEffects)
	// Workflow and API-backed commands call the authenticated cloud control
	// plane, even if they have no declared side-effects.
	requiresAuth := len(spec.Output.Effects) > 0 || len(spec.Output.ConditionalEffects) > 0 ||
		desc.Source == command.SourceWorkflow || desc.API != nil
	schema := CommandSchema{
		Name:    spec.ID,
		Kind:    "command",
		Summary: spec.Short,
		Aliases: append([]string(nil), spec.Aliases...),

		Mutation:                   mutation || conditionalMutation || spec.LocalMutation,
		CreatesResource:            createsResource,
		ConditionalCreatesResource: !createsResource && conditionalCreate,

		Idempotency:     spec.Idempotency,
		SupportsDryRun:  false,
		Interactive:     schemaInteractive(spec),
		RequiresAuth:    requiresAuth && !spec.LocalOnly,
		SupportsJson:    spec.SupportsJSON,
		SupportsNdjson:  spec.SupportsNDJSON,
		SupportsJq:      spec.SupportsJSON || spec.SupportsNDJSON,
		SupportsRequest: false,
		RequestSchema:   descriptorRequestSchema(spec),
		Args:            commandArgsToSchema(spec.Args),
		Flags:           commandFlagsToSchema(spec.Flags),
		Examples:        append([]string(nil), spec.Examples...),
		Output:          spec.Output.DataType,
		Failures:        append([]string(nil), spec.Failures...),

		AggregatesCloudFailures: spec.AggregatesCloudFailures,
	}
	if api := desc.API; api != nil {
		ApplyAPIRequest(&schema, *api)
	}
	if schema.Idempotency == "" && AcceptsClientToken(schema.RequestSchema) {
		schema.Idempotency = "client_token"
	}
	return schema
}

// schemaInteractive mirrors the output contract: a command that cannot emit
// JSON or NDJSON normally needs a terminal, unless it is declared unattended.
func schemaInteractive(spec command.Spec) bool {
	return !spec.SupportsJSON && !spec.SupportsNDJSON && !spec.Unattended
}

// descriptorRequestSchema carries the --request members a descriptor declares
// on its own. API members are added from the active binding by ApplyAPIRequest.
func descriptorRequestSchema(spec command.Spec) *RequestSchema {
	if len(spec.RequestAnyOf) == 0 && len(spec.RequestPropertyEnums) == 0 {
		return nil
	}
	schema := &RequestSchema{Type: "object", AdditionalProperties: false}
	for _, required := range spec.RequestAnyOf {
		schema.AnyOf = append(schema.AnyOf, RequirementSchema{Required: append([]string(nil), required...)})
	}
	if len(spec.RequestPropertyEnums) > 0 {
		schema.Properties = map[string]PropertySchema{}
		for name, values := range spec.RequestPropertyEnums {
			schema.Properties[name] = PropertySchema{Type: "enum", Values: append([]string(nil), values...)}
		}
	}
	return schema
}

func schemaEffects(effects []string) (mutation, createsResource bool) {
	for _, effect := range effects {
		kind, _, _ := command.ParseEffect(effect)
		switch kind {
		case "create":
			mutation = true
			createsResource = true
		case "update", "delete":
			mutation = true
		}
	}
	return mutation, createsResource
}

func commandArgsToSchema(args []command.ArgSpec) []ArgSchema {
	out := make([]ArgSchema, 0, len(args))
	for _, arg := range args {
		out = append(out, ArgSchema{
			Name:      ArgName(arg.Name),
			Type:      "string",
			Required:  arg.Required,
			Variadic:  arg.Repeatable,
			AfterDash: arg.AfterDash,
		})
	}
	return out
}

func ArgName(name string) string {
	parts := strings.FieldsFunc(name, func(r rune) bool {
		return r == '-' || r == '_' || r == ' ' || r == '.'
	})
	if len(parts) == 0 {
		return ""
	}
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	return strings.Join(parts, "")
}

func commandFlagsToSchema(flags []command.FlagSpec) []FlagSchema {
	out := make([]FlagSchema, 0, len(flags))
	for _, flag := range flags {
		if flag.Hidden {
			continue
		}
		typ := flag.SchemaType
		if typ == "" {
			typ = schemaFlagType(flag.Type)
		}
		schema := FlagSchema{
			Name:             flag.Name,
			Shorthand:        flag.Shorthand,
			Type:             typ,
			Required:         flag.Required,
			Description:      flag.Usage,
			Format:           flag.Format,
			Fields:           append([]string(nil), flag.Fields...),
			Examples:         append([]string(nil), flag.Examples...),
			Values:           append([]string(nil), flag.Values...),
			IncompatibleWith: append([]string(nil), flag.IncompatibleWith...),
			AllowsOutput:     append([]string(nil), flag.AllowsOutput...),
		}
		if flag.Default != nil {
			schema.Default = fmt.Sprint(flag.Default)
		}
		out = append(out, schema)
	}
	return out
}

func schemaFlagType(flagType command.FlagType) string {
	switch flagType {
	case command.FlagInt:
		return "integer"
	case command.FlagStringArray:
		return "string_array"
	default:
		return string(flagType)
	}
}

// ApplyAPIRequest uses the final descriptor for exposed inputs, including
// wrapper overrides, and the wire contract for request-only properties.
func ApplyAPIRequest(schema *CommandSchema, api command.APIBinding) {
	catalog := apimeta.Get()
	if !catalog.HasObject(api.RequestType) {
		return
	}
	schema.SupportsRequest = !api.DisableRequestFlag
	if schema.SupportsRequest {
		if supports, ok := requestio.SupportsGeneratedSkeleton(schema.Name); !ok || supports {
			ensureSchemaFlag(schema, FlagSchema{Name: "generate-skeleton", Type: "bool"})
		}
	}
	fields := map[string]apicli.FieldSpec{}
	for _, field := range api.Fields {
		fields[field.Name] = field
	}
	if schema.RequestSchema == nil {
		schema.RequestSchema = &RequestSchema{Type: "object"}
	}
	properties := map[string]PropertySchema{}
	required := []string{}
	for member := range catalog.Members(api.RequestType) {
		field, hasField := fields[member.Name]
		if api.DisableRequestFlag && !hasField {
			continue
		}
		property := schema.RequestSchema.Properties[member.Name]
		kind := RequestPropertyType(member.Type)
		if property.Type != "enum" || kind != "string" {
			property.Type = kind
		}
		for _, input := range field.Inputs {
			if input.Positional || input.Flag == "" {
				continue
			}
			if property.CliFlag == nil {
				property.CliFlag = cliFlag(input.Flag)
				property.Aliases = slices.Clone(input.Aliases)
			}
			for i := range schema.Flags {
				flag := &schema.Flags[i]
				if flag.Name != input.Flag {
					continue
				}
				if field.Parser == "common.default_json" {
					flag.Type = "json"
				}
				if input.SchemaType == "enum" && flag.Type == "string" {
					flag.Type = "enum"
				}
				if input.SchemaUsage != "" && flag.Description == input.Usage {
					flag.Description = input.SchemaUsage
				}
				break
			}
		}
		properties[member.Name] = property
		isRequired := member.Required
		if api.DisableRequestFlag {
			isRequired = field.Required
		}
		if isRequired {
			required = append(required, member.Name)
		}
	}
	schema.RequestSchema.Properties = properties
	schema.RequestSchema.Required = required
}

// AcceptsClientToken keeps the reported idempotency derived from the
// request contract. Retry hints in withIdempotencyHint depend on it, so a new
// ClientToken command must not stay at "none" until someone edits a list.
func AcceptsClientToken(request *RequestSchema) bool {
	if request == nil {
		return false
	}
	_, ok := request.Properties[clientTokenProperty]
	return ok
}

func RequestPropertyType(apiType string) string {
	switch apiType {
	case "list":
		return "array"
	case "int":
		return "integer"
	default:
		return apiType
	}
}

func ensureSchemaFlag(schema *CommandSchema, flag FlagSchema) {
	for i := range schema.Flags {
		if schema.Flags[i].Name == flag.Name {
			existing := schema.Flags[i]
			if existing.Type == "" {
				existing.Type = flag.Type
			}
			if existing.Description == "" {
				existing.Description = flag.Description
			}
			if existing.Shorthand == "" {
				existing.Shorthand = flag.Shorthand
			}
			if existing.Format == "" {
				existing.Format = flag.Format
			}
			if existing.Default == "" {
				existing.Default = flag.Default
			}
			if len(existing.Examples) == 0 {
				existing.Examples = flag.Examples
			}
			if len(existing.Values) == 0 {
				existing.Values = flag.Values
			}
			if len(existing.IncompatibleWith) == 0 {
				existing.IncompatibleWith = flag.IncompatibleWith
			}
			if len(existing.AllowsOutput) == 0 {
				existing.AllowsOutput = flag.AllowsOutput
			}
			schema.Flags[i] = existing
			return
		}
	}
	schema.Flags = append(schema.Flags, flag)
}
