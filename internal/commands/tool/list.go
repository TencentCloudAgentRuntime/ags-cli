package tool

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/sandboxconfig"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/toolcopy"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

func listDef() command.Def {
	api := apicli.BindingFor("tool.list")
	spec := api.CommandSpec()
	spec.Output.DataType = "ToolList"
	spec.Output.Description = "Tool list with normalized items and pagination metadata."
	spec.Failures = []string{"INVALID_PAGINATION"}
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		if !req.HasRequest() {
			if err := validateRequest(req); err != nil {
				return nil, err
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
		offset := req.Flags["offset"].Int
		limit := effectiveLimit(req)
		return toolListResult(response, offset, limit, result)
	})
}

func validateRequest(req command.Request) error {
	offset := req.Flags["offset"].Int
	if offset < 0 {
		return output.NewError(failure.InvalidPagination, fmt.Sprintf("--offset must be >= 0 (got %d)", offset), "Use a non-negative pagination offset.")
	}
	if limitChanged(req) {
		limit := req.Flags["limit"].Int
		if limit < 0 {
			return output.NewError(failure.InvalidPagination, fmt.Sprintf("--limit must be >= 0 (got %d)", limit), "Use a non-negative pagination limit.")
		}
	}
	return nil
}

func toolListResult(response apivalue.Object, offset int, limit *int, base *command.Result) (*command.Result, error) {
	tools, err := response.ReadObjects("SandboxToolSet")
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, len(tools))
	for i, tool := range tools {
		items[i] = canonicalData(tool)
	}
	pagination := map[string]any{
		"Offset":     offset,
		"Total":      int(response.Int64("TotalCount")),
		"NextCursor": nil,
	}
	if limit != nil {
		pagination["Limit"] = *limit
	}
	data := map[string]any{
		"Items":      items,
		"Pagination": pagination,
	}
	apivalue.ExtendResponse(data, response, "SandboxToolSet", "TotalCount", "RequestId")
	return &command.Result{
		Data:      data,
		Warnings:  base.Warnings,
		Effects:   base.Effects,
		ExitCode:  base.ExitCode,
		Failure:   base.Failure,
		MetaExtra: base.MetaExtra,
		Text: func(w io.Writer) {
			renderToolList(w, tools, int(response.Int64("TotalCount")))
		},
	}, nil
}

func renderToolList(w io.Writer, tools []apivalue.Object, total int) {
	if len(tools) == 0 {
		fmt.Fprintln(w, "No tools found")
		return
	}
	headers := []string{"ID", "NAME", "TYPE", "STATUS", "NETWORK", "DESCRIPTION", "TAGS", "CREATED"}
	headers = append(headers, sandboxconfig.Headers(true)...)

	rows := make([][]string, len(tools))
	for i, tool := range tools {
		networkMode := tool.Object("NetworkConfiguration").String("NetworkMode")
		if networkMode == "" {
			networkMode = "-"
		}
		status := tool.String("Status")
		if status == "" {
			status = "-"
		}
		rows[i] = []string{
			tool.String("ToolId"),
			tool.String("ToolName"),
			tool.String("ToolType"),
			status,
			networkMode,
			output.TruncateString(tool.String("Description"), 40),
			strings.Join(toolcopy.SortedTags(tool.Objects("Tags")), ","),
			formatShortTime(tool.String("CreateTime")),
		}
		rows[i] = append(rows[i], sandboxconfig.Values(tool, true)...)
	}
	textview.PrintTableWithPagination(w, headers, rows, len(rows), total)
}

func effectiveLimit(req command.Request) *int {
	if !limitChanged(req) {
		return nil
	}
	limit := req.Flags["limit"].Int
	return &limit
}

func limitChanged(req command.Request) bool {
	flag, ok := req.Flags["limit"]
	return ok && flag.Changed
}
