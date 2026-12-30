package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// RawCallResult re-exports the control-plane raw response shape used by this
// command's JSON output.
type RawCallResult = controlplane.RawCallResult

func callDef() command.Def {
	spec := command.Spec{
		ID:    "api.call",
		Path:  []string{"api", "call"},
		Use:   "call <Action>",
		Short: "Send a raw API request",
		Examples: []string{
			"Example - Send inline JSON:\n  agr api call DescribeSandboxInstanceList --request '{}' -o json",
			"Example - Read JSON from a file:\n  agr api call DescribeSandboxInstanceList --request @req.json",
			"Example - Read JSON from stdin:\n  agr api call DescribeSandboxInstanceList --request -",
		},
		Args: []command.ArgSpec{
			{Name: "Action", Required: true, Description: "Tencent Cloud AGS action name."},
		},
		Flags: []command.FlagSpec{
			{Name: "request", Usage: "Raw API request body as JSON, @file, or - for stdin", Type: command.FlagString, Required: true},
		},
		SupportsJSON: true,
		Output: command.OutputSpec{
			DataType:           "RawAPIResponse",
			ConditionalEffects: []string{"create:*", "update:*", "delete:*"},
			Description:        "Raw control-plane API response.",
		},
		Failures: []string{"MISSING_ACTION", "MISSING_REQUIRED_FLAG", "INVALID_REQUEST_JSON", "INVALID_REQUEST_INPUT"},
	}
	return command.Def{
		Spec: spec,
		Groups: []command.GroupSpec{
			{
				Path:  []string{"api"},
				Use:   "api",
				Short: "Low-level API access",
				Long:  "Raw API access for debugging and unmapped control-plane operations.",
			},
		},
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			caller := deps.RawAPI
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					action := req.ArgValues["Action"]
					if strings.TrimSpace(action) == "" {
						return nil, output.NewError(failure.MissingAction, "agr api call requires an <Action> argument", "Run: agr api call <Action> --request '{\"...\":\"...\"}'.")
					}
					flag := req.Flags["request"]
					if !flag.Changed || strings.TrimSpace(flag.String) == "" {
						return nil, output.NewError(failure.MissingRequiredFlag, "--request is required for 'agr api call'", "Provide a JSON object via --request, --request @file, or --request -.")
					}
					raw, err := req.InputSource.ReadFlagFrom(flag.String, req.Stdin)
					if err != nil {
						return nil, err
					}
					var probe map[string]any
					if err := json.Unmarshal(raw, &probe); err != nil {
						return nil, output.NewError(failure.InvalidRequestJSON, fmt.Sprintf("invalid JSON in --request: %v", err), "Provide a valid JSON object as --request.").WithCause(output.WithContext(err, map[string]any{"Stage": "request_parse", "Field": "request"}))
					}
					if probe == nil {
						return nil, output.NewError(failure.InvalidRequestJSON, "--request must be a JSON object", "The top-level value must be a JSON object, not an array or scalar.")
					}
					callResult := &RawCallResult{
						Response: probe,
						Warnings: []string{
							"agr api call sent as a raw payload; this bypasses resource command mapping.",
						},
					}
					if caller != nil {
						var err error
						callResult, err = caller.RawCall(ctx, action, raw)
						if err != nil {
							return nil, err
						}
					}
					if callResult == nil {
						callResult = &RawCallResult{}
					}
					return &command.Result{
						Data: map[string]any{
							"Action":     action,
							"RequestRaw": json.RawMessage(raw),
							"Response":   callResult.Response,
						},
						Text: func(w io.Writer) {
							endpoint := ""
							if callResult.MetaExtra != nil {
								endpoint, _ = callResult.MetaExtra["CloudEndpoint"].(string)
							}
							if endpoint == "" {
								fmt.Fprintf(w, "Action: %s\n", action)
							} else {
								fmt.Fprintf(w, "Action: %s (raw call via %s)\n", action, endpoint)
							}
							pretty, _ := json.MarshalIndent(callResult.Response, "", "  ")
							fmt.Fprintln(w, string(pretty))
						},
						Warnings:  callResult.Warnings,
						MetaExtra: callResult.MetaExtra,
					}, nil
				}),
			}, nil
		},
	}
}
