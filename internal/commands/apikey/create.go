package apikey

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
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

func createDef() command.Def {
	api := apicli.BindingFor("apikey.create")
	spec := api.CommandSpec()
	spec.Output.DataType = "APIKeyCreateData"
	spec.Output.Description = "API key create result."
	spec.Failures = []string{"MISSING_REQUIRED_FLAG"}
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		deps := call.Deps
		if !req.HasRequest() {
			name := req.Flags["name"].String
			if strings.TrimSpace(name) == "" {
				return nil, output.NewError(failure.MissingRequiredFlag, "API key name (-n/--name) is required", "Provide a non-empty value for --name.")
			}
		}
		apiReq, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		result, err := call.Executor.Execute(ctx, apiReq)
		if err != nil {
			return nil, err
		}
		response, decodeErr := apivalue.Decode(result.Data)
		if decodeErr != nil {
			return nil, decodeErr
		}
		if response.String("KeyId") == "" || response.String("APIKey") == "" {
			return nil, fmt.Errorf("API key response is missing KeyId or APIKey")
		}
		keyID := response.String("KeyId")
		result.Data = apivalue.ExtendResponse(map[string]any{
			"KeyId":  keyID,
			"Name":   response.String("Name"),
			"ApiKey": response.String("APIKey"),
		}, response, "APIKey", "RequestId")
		result.Effects = append(result.Effects, output.Effect{Kind: "create", Resource: "apikey", Id: keyID})
		result.Text = func(w io.Writer) {
			fmt.Fprintf(w, "API key created: %s\n", keyID)
			fmt.Fprintf(deps.IO.ErrOut, "Warning: Save this API key securely - it will not be shown again!\n")
			textview.PrintKV(w, []textview.KeyValue{
				{Key: "KeyID", Value: keyID},
				{Key: "Name", Value: response.String("Name")},
				{Key: "APIKey", Value: response.String("APIKey")},
			})
		}
		return result, nil
	})
}
