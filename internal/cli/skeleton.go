package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	requestio "github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
)

var generateSkeleton bool

func supportsSkeleton(commandName string) bool {
	// A mapped command supports `--generate-skeleton` only when its
	// request object actually has request fields. Commands without
	// fields (e.g. apikey.list with an empty DescribeAPIKeyListRequest)
	// have nothing meaningful to skeletonize.
	if supports, ok := requestio.SupportsGeneratedSkeleton(commandName); ok {
		return supports
	}
	def, ok := lookupDef(commandName)
	return ok && schemaFromDef(def).SupportsRequest
}

// skeletonResult emits an empty request body for the given command. The
// preferred source is the API generator's per-command skeleton, which
// is always derived from the effective API + mapping.yaml. Descriptor-derived
// schema is only consulted as a fallback for commands that have no mapping yet.
func skeletonResult(commandName string) (*CmdResult, error) {
	if tmpl, ok := requestio.GeneratedSkeleton(commandName); ok {
		return OK(tmpl, func(w io.Writer) {
			b, _ := json.MarshalIndent(tmpl, "", "  ")
			fmt.Fprintln(w, string(b))
		}), nil
	}
	var schema *RequestSchema
	if def, ok := lookupDef(commandName); ok {
		schema = schemaFromDef(def).RequestSchema
	}
	if schema == nil {
		return nil, output.NewError(failure.SkeletonUnsupported, "--generate-skeleton is only supported for request-based commands", "Run: agr schema -o json")
	}
	tmpl := map[string]any{}
	for name, prop := range schema.Properties {
		switch prop.Type {
		case "array":
			tmpl[name] = []any{}
		case "object":
			tmpl[name] = nil
		case "integer":
			tmpl[name] = 0
		case "bool":
			tmpl[name] = false
		case "enum":
			if len(prop.Values) > 0 {
				tmpl[name] = prop.Values[0]
			} else {
				tmpl[name] = ""
			}
		default:
			tmpl[name] = ""
		}
	}
	return OK(tmpl, func(w io.Writer) {
		b, _ := json.MarshalIndent(tmpl, "", "  ")
		fmt.Fprintln(w, string(b))
	}), nil
}
