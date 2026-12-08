package list

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	instanceview "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/internal/instanceview"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/sandboxconfig"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/pagination"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	ags "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ags/v20250920"
)

const allPageLimit = 100

// Module returns this package's command module.
func Module() command.Module {
	api := APIDescriptor()
	spec := api.CommandSpec()
	spec.Output = command.OutputSpec{
		DataType:    "InstanceList",
		Description: "Instance list with normalized items and pagination metadata.",
	}
	spec.Failures = []string{"INVALID_PAGINATION"}
	spec.Long += "\n\nUse --all to fetch every page in the current configured region."
	spec.Examples = append(spec.Examples, "agr instance list --all")
	spec.Flags = append(spec.Flags, command.FlagSpec{
		Name:     "all",
		Usage:    "Fetch all pages of instances in the current configured region",
		Type:     command.FlagBool,
		Workflow: true,
	})
	return command.Module{
		Descriptor: command.Descriptor{
			Spec: spec,
			Generated: &command.Descriptor{
				Spec:   api.CommandSpec(),
				Groups: api.Groups,
				API:    api,
				Source: command.SourceAPICli,
			},
			Groups: api.Groups,
			API:    api,
			Source: command.SourceMixedAPI,
		},
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			builder := apicli.NewRequestBuilder(api)
			executor := apicli.NewExecutor(api, deps.ControlPlane)
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					if !requestFlag(req) {
						if err := validateRequest(req); err != nil {
							return nil, err
						}
					}
					apiReq, err := builder.Build(req)
					if err != nil {
						return nil, err
					}
					if err := validatePaginationRequest(apiReq); err != nil {
						return nil, err
					}
					if boolFlag(req, "all") {
						return listAllInstances(ctx, executor, apiReq, deps.Spinner())
					}
					result, err := executor.Execute(ctx, apiReq)
					if err != nil {
						return nil, err
					}
					response, decodeErr := apivalue.Decode(result.Data)
					if decodeErr != nil {
						return nil, decodeErr
					}
					offset := intFlag(req, "offset")
					limit := effectiveLimit(req)
					return instanceListResult(response, offset, limit, result)
				}),
			}, nil
		},
	}
}

func validateRequest(req command.Request) error {
	offset := intFlag(req, "offset")
	if offset < 0 {
		return output.NewUsageError("INVALID_PAGINATION", fmt.Sprintf("--offset must be >= 0 (got %d)", offset), "Use a non-negative pagination offset.")
	}
	if limitChanged(req) {
		limit := intFlag(req, "limit")
		if limit < 0 {
			return output.NewUsageError("INVALID_PAGINATION", fmt.Sprintf("--limit must be >= 0 (got %d)", limit), "Use a non-negative pagination limit.")
		}
	}
	if boolFlag(req, "all") && paginationFlagsChanged(req) {
		return output.NewUsageError("INVALID_PAGINATION", "--all cannot be combined with pagination flags", "Use either --all for the complete list, or pagination flags for one page.")
	}
	return nil
}

func validatePaginationRequest(request map[string]any) error {
	if maxResults, ok := integerRequestValue(request["MaxResults"]); ok && (maxResults < 0 || maxResults > 100) {
		return output.NewUsageError("INVALID_PAGINATION", fmt.Sprintf("--max-results/MaxResults must be between 0 and 100 (got %d)", maxResults), "Use a token pagination page size no greater than 100.")
	}
	offsetMode := requestHasAny(request, "Offset", "Limit")
	tokenMode := requestHasAny(request, "MaxResults", "NextToken", "NeedTotalCount")
	if offsetMode && tokenMode {
		return output.NewUsageError("INVALID_PAGINATION", "offset pagination cannot be combined with token pagination", "Use --offset/--limit or --max-results/--next-token/--need-total-count, not both.")
	}
	if _, needTotalCount := request["NeedTotalCount"]; needTotalCount && !requestHasAny(request, "MaxResults", "NextToken") {
		return output.NewUsageError("INVALID_PAGINATION", "NeedTotalCount requires token pagination", "Include MaxResults or NextToken when requesting NeedTotalCount.")
	}
	return nil
}

func integerRequestValue(value any) (int64, bool) {
	switch value := value.(type) {
	case int:
		return int64(value), true
	case int64:
		return value, true
	case json.Number:
		integer, err := value.Int64()
		return integer, err == nil
	default:
		return 0, false
	}
}

func requestHasAny(request map[string]any, names ...string) bool {
	for _, name := range names {
		if _, ok := request[name]; ok {
			return true
		}
	}
	return false
}

func paginationFlagsChanged(req command.Request) bool {
	for _, name := range []string{"offset", "limit", "max-results", "next-token", "need-total-count"} {
		if flagChanged(req, name) {
			return true
		}
	}
	return false
}

type instanceListExecutor interface {
	Execute(context.Context, map[string]any) (*command.Result, error)
}

func listAllInstances(ctx context.Context, executor instanceListExecutor, baseRequest map[string]any, sp *progress.Spinner) (*command.Result, error) {
	type pageMeta struct {
		result   *command.Result
		response apivalue.Object
	}
	key := func(item apivalue.Object) string { return item.String("InstanceId") }
	idCount := instanceIDCount(baseRequest)
	opts := pagination.Options[apivalue.Object]{
		PageLimit:      allPageLimit,
		SinglePageOnly: idCount > 0 || hasStandaloneUnhealthyStatus(baseRequest),
		KeyFunc:        key,
		Spinner:        sp,
		ResourceLabel:  "instances",
		FilterHint:     "Narrow the query with --tool-id, --filters, or --instance-ids.",
	}
	fetchAll := func(base map[string]any, opts pagination.Options[apivalue.Object]) (pagination.Result[apivalue.Object], error) {
		return pagination.FetchAll(ctx, func(pageCtx context.Context, offset, limit int) (pagination.Page[apivalue.Object], error) {
			request := cloneRequest(base)
			request["Limit"] = limit
			request["Offset"] = offset
			result, err := executor.Execute(pageCtx, request)
			if err != nil {
				return pagination.Page[apivalue.Object]{}, err
			}
			response, err := apivalue.Decode(result.Data)
			if err != nil {
				return pagination.Page[apivalue.Object]{}, err
			}
			instances, err := response.ReadObjects("InstanceSet")
			if err != nil {
				return pagination.Page[apivalue.Object]{}, err
			}
			return pagination.Page[apivalue.Object]{
				Items:      instances,
				TotalCount: response.Int64("TotalCount"),
				Meta:       pageMeta{result: result, response: response},
			}, nil
		}, opts)
	}

	var first, last pageMeta
	var items []apivalue.Object
	var total int64
	if idCount <= allPageLimit {
		res, err := fetchAll(baseRequest, opts)
		if err != nil {
			return nil, err
		}
		first, last = res.FirstMeta.(pageMeta), res.LastMeta.(pageMeta)
		items, total = res.Items, res.TotalCount
	} else {
		// InstanceIds queries can ignore Offset. Each batch requests one page.
		request := cloneRequest(baseRequest)
		seen := make(map[string]struct{}, idCount)
		batches := (idCount-1)/allPageLimit + 1
		if sp == nil {
			sp = progress.Nop()
		}
		defer sp.Cleanup()
		sp.StartAfter(pagination.DefaultProgressDelay, fmt.Sprintf("Fetching instances (batch 1/%d)...", batches))
		opts.Spinner = progress.Nop()

		rawItemsFetched := 0
		for batch := range batches {
			start := batch * allPageLimit
			end := start + min(allPageLimit, idCount-start)
			switch ids := baseRequest["InstanceIds"].(type) {
			case []string:
				request["InstanceIds"] = slices.Clip(ids[start:end])
			case []any:
				request["InstanceIds"] = slices.Clip(ids[start:end])
			}
			res, err := fetchAll(request, opts)
			if err != nil {
				if batch == 0 || ctx.Err() != nil {
					return nil, err
				}
				return nil, output.WithContext(client.ClassifyCloudError(err), map[string]any{
					"PagesFetched": batch,
					"ItemsFetched": rawItemsFetched,
					"TotalPages":   batches,
					"FailedBatch":  batch + 1,
					"FilterHint":   opts.FilterHint,
				})
			}
			rawItemsFetched += len(res.Items)
			last = res.LastMeta.(pageMeta)
			if batch == 0 {
				first = res.FirstMeta.(pageMeta)
			}
			batchKeys := make(map[string]struct{}, len(res.Items))
			for _, item := range res.Items {
				id := key(item)
				if id != "" {
					if _, exists := seen[id]; exists {
						continue
					}
					batchKeys[id] = struct{}{}
				}
				items = append(items, item)
			}
			maps.Copy(seen, batchKeys)
			sp.Update(fmt.Sprintf("Fetching instances: %d fetched (batch %d/%d)...", rawItemsFetched, batch+1, batches))
		}
	}
	last.response["InstanceSet"] = items
	if total <= 0 {
		total = int64(len(items))
	}
	last.response["TotalCount"] = int(total)
	return instanceListResult(last.response, 0, intPtr(allPageLimit), first.result, listRenderOptions{
		All:    true,
		Region: config.GetRegion(),
	})
}

func cloneRequest(in map[string]any) map[string]any {
	if in == nil {
		return make(map[string]any)
	}
	return maps.Clone(in)
}

func instanceIDCount(req map[string]any) int {
	switch ids := req["InstanceIds"].(type) {
	case []string:
		return len(ids)
	case []any:
		return len(ids)
	}
	return 0
}

func hasStandaloneUnhealthyStatus(req map[string]any) bool {
	filters, err := apivalue.Object(req).ReadObjects("Filters")
	if err != nil {
		return false
	}
	var unhealthy bool
	for _, filter := range filters {
		if !strings.EqualFold(filter.String("Name"), "status") {
			continue
		}
		// ReadObjects normalizes typed slices to []any.
		values, _ := filter["Values"].([]any)
		for _, value := range values {
			status, ok := value.(string)
			if !ok || !strings.EqualFold(strings.TrimSpace(status), "UNHEALTHY") {
				return false
			}
			unhealthy = true
		}
	}
	return unhealthy
}

func intPtr(value int) *int {
	return &value
}

type listRenderOptions struct {
	All    bool
	Region string
}

func instanceListResult(response apivalue.Object, offset int, limit *int, base *command.Result, opts ...listRenderOptions) (*command.Result, error) {
	instances, err := response.ReadObjects("InstanceSet")
	if err != nil {
		return nil, err
	}
	var renderOpts listRenderOptions
	if len(opts) > 0 {
		renderOpts = opts[0]
	}
	items := make([]map[string]any, len(instances))
	for i, instance := range instances {
		items[i] = instanceview.CanonicalData(instance)
		if renderOpts.Region != "" {
			items[i]["Region"] = renderOpts.Region
		}
	}
	var nextCursor any
	if nextToken := response.String("NextToken"); nextToken != "" {
		nextCursor = nextToken
	}
	pagination := map[string]any{
		"Offset":     offset,
		"Total":      int(response.Int64("TotalCount")),
		"NextCursor": nextCursor,
	}
	if limit != nil {
		pagination["Limit"] = *limit
	}
	data := map[string]any{
		"Items":      items,
		"Pagination": pagination,
	}
	if requestID := response.String("RequestId"); renderOpts.All && requestID != "" {
		data["RequestId"] = requestID
	}
	apivalue.ExtendResponse(data, response, "InstanceSet", "TotalCount", "NextToken", "RequestId")
	return &command.Result{
		Data:      data,
		Warnings:  base.Warnings,
		Effects:   base.Effects,
		ExitCode:  base.ExitCode,
		Failure:   base.Failure,
		MetaExtra: base.MetaExtra,
		Text: func(w io.Writer) {
			renderInstanceList(w, response, renderOpts)
		},
	}, nil
}

func effectiveLimit(req command.Request) *int {
	if !limitChanged(req) {
		return nil
	}
	limit := intFlag(req, "limit")
	return &limit
}

func limitChanged(req command.Request) bool {
	flag, ok := req.Flags["limit"]
	return ok && flag.Changed
}

func requestFlag(req command.Request) bool {
	flag, ok := req.Flags["request"]
	return ok && flag.Changed && strings.TrimSpace(flag.String) != ""
}

func intFlag(req command.Request, name string) int {
	flag, ok := req.Flags[name]
	if !ok {
		return 0
	}
	return flag.Int
}

func boolFlag(req command.Request, name string) bool {
	flag, ok := req.Flags[name]
	return ok && flag.Bool
}

func flagChanged(req command.Request, name string) bool {
	flag, ok := req.Flags[name]
	return ok && flag.Changed
}

func renderInstanceList(w io.Writer, value any, opts ...listRenderOptions) {
	var response ags.DescribeSandboxInstanceListResponseParams
	if err := apivalue.Project(value, &response); err != nil {
		fmt.Fprintln(w, value)
		return
	}

	if len(response.InstanceSet) == 0 {
		fmt.Fprintln(w, "No instances found")
		return
	}

	headers := []string{"ID", "TOOL", "STATUS", "TIMEOUT", "EXPIRES", "MOUNTS", "CREATED"}
	headers = append(headers, sandboxconfig.Headers(false)...)
	var renderOpts listRenderOptions
	if len(opts) > 0 {
		renderOpts = opts[0]
	}
	if renderOpts.Region != "" {
		headers = append([]string{"REGION"}, headers...)
	}
	rows := make([][]string, len(response.InstanceSet))
	rawInstances := rawInstanceRows(value)
	for i, inst := range response.InstanceSet {
		timeout := "-"
		if inst.TimeoutSeconds != nil {
			timeout = instanceview.Timeout(*inst.TimeoutSeconds)
		}
		expires := "-"
		if inst.ExpiresAt != nil && *inst.ExpiresAt != "" {
			expires = instanceview.TimeShort(*inst.ExpiresAt)
		}
		rows[i] = []string{
			instanceview.DerefString(inst.InstanceId),
			instanceview.DerefString(inst.ToolName),
			instanceview.DerefString(inst.Status),
			timeout,
			expires,
			instanceview.MountOptionsSummary(inst.MountOptions),
			instanceview.TimeShort(instanceview.DerefString(inst.CreateTime)),
		}
		if i < len(rawInstances) {
			rows[i] = append(rows[i], sandboxconfig.Values(rawInstances[i], false)...)
		} else {
			rows[i] = append(rows[i], make([]string, len(sandboxconfig.Headers(false)))...)
		}
		if renderOpts.Region != "" {
			rows[i] = append([]string{renderOpts.Region}, rows[i]...)
		}
	}
	instanceview.PrintTableWithPagination(w, headers, rows, len(response.InstanceSet), instanceview.DerefInt64(response.TotalCount))
}

func rawInstanceRows(value any) []apivalue.Object {
	raw, err := apivalue.Decode(value)
	if err != nil {
		return nil
	}
	rows, err := raw.ReadObjects("InstanceSet")
	if err != nil {
		return nil
	}
	return rows
}
