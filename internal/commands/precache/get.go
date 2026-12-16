package precache

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func getDef() command.Def {
	api := apicli.BindingFor("pre-cache-image-task.get")
	spec := api.CommandSpec()
	spec.RequestPropertyEnums = map[string][]string{"ImageRegistryType": {"enterprise", "personal", "custom"}}
	spec.Failures = []string{"MISSING_REQUIRED_INPUT", "CONFLICTING_INPUTS"}
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		apiReq, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		if err := validateSelector(apiReq); err != nil {
			return nil, err
		}
		result, err := call.Executor.Execute(ctx, apiReq)
		if err != nil {
			return nil, err
		}
		result.Text = func(w io.Writer) {
			fmt.Fprintln(w, "OK")
			response, _ := apivalue.Decode(result.Data)
			for _, field := range []string{"IdleTTL", "ExpireTime"} {
				if value, ok := response[field].(string); ok {
					fmt.Fprintf(w, "%s: %s\n", field, value)
				}
			}
		}
		return result, nil
	})
}

// Validate the assembled request so flags and every JSON transport share the
// same selector contract before any control-plane call.
func validateSelector(req map[string]any) error {
	id, hasID := req["PreCacheImageId"]
	if req["PreCacheType"] == "image_volume" && hasID {
		return output.NewUsageError("CONFLICTING_INPUTS", "image_volume pre-cache tasks cannot be queried by task ID", "Use --pre-cache-type image_volume with <image-digest>, --image, and --image-registry-type; omit --pre-cache-image-id and PreCacheImageId from --request.")
	}
	tripleFields := []string{"Image", "ImageDigest", "ImageRegistryType"}
	hasTriple := false
	completeTriple := true
	for _, field := range tripleFields {
		value, present := req[field]
		hasTriple = hasTriple || present
		text, ok := value.(string)
		completeTriple = completeTriple && ok && strings.TrimSpace(text) != ""
	}
	hint := "Provide --pre-cache-image-id alone, or <image-digest> with --image and --image-registry-type."
	if hasID && hasTriple {
		return output.NewUsageError("CONFLICTING_INPUTS", "task ID and image triple are mutually exclusive", hint)
	}
	if hasID {
		text, ok := id.(string)
		if ok && strings.TrimSpace(text) != "" {
			return nil
		}
	} else if completeTriple {
		return nil
	}
	return output.NewUsageError("MISSING_REQUIRED_INPUT", "provide a non-empty task ID or a complete image triple", hint)
}
