package precache

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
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
	tripleFields := []string{"Image", "ImageDigest", "ImageRegistryType"}
	hasTriple := false
	completeTriple := true
	for _, field := range tripleFields {
		value, present := req[field]
		hasTriple = hasTriple || present
		text, ok := value.(string)
		completeTriple = completeTriple && ok && strings.TrimSpace(text) != ""
	}
	hint := "Use --pre-cache-image-id pcimg-example or --pre-cache-type image_volume --pre-cache-image-id pcvol-example. For lookup by image, supply <image-digest> with --image and --image-registry-type instead of an ID."
	if hasID && hasTriple {
		return output.NewError(failure.ConflictingInputs, "task ID and image triple are mutually exclusive", hint)
	}
	if hasID {
		text, ok := id.(string)
		if ok && strings.TrimSpace(text) != "" {
			return nil
		}
	} else if completeTriple {
		return nil
	}
	return output.NewError(failure.MissingRequiredInput, "provide a non-empty task ID or a complete image triple", hint)
}
