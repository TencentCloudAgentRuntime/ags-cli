package instance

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
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/sandboxconfig"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/pagination"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

const allPageLimit = 100

func listDef() command.Def {
	api := apicli.BindingFor("instance.list")
	spec := api.CommandSpec()
	spec.Output.DataType = "InstanceList"
	spec.Output.Description = "Instance list with normalized items and pagination metadata."
	spec.Failures = []string{"INVALID_PAGINATION"}
	spec.Long += "\n\nUse --all to fetch every page in the current configured region."
	spec.Examples = append(spec.Examples, "agr instance list --all")
	spec.Flags = append(spec.Flags, command.FlagSpec{
		Name:     "all",
		Usage:    "Fetch all pages of instances in the current configured region",
		Type:     command.FlagBool,
		Workflow: true,
	})
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		deps := call.Deps
		if !req.HasRequest() {
			if err := validateRequest(req); err != nil {
				return nil, err
			}
		}
		apiReq, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		if err := validatePaginationRequest(apiReq); err != nil {
			return nil, err
		}
		if req.Flags["all"].Bool {
			return listAllInstances(ctx, call.Executor, apiReq, deps)
		}
		result, err := call.Executor.Execute(ctx, apiReq)
		if err == nil {
			observe.Emit(ctx, observe.PageFetched, 1)
		}
		if err != nil {
			return nil, err
		}
		response, decodeErr := apivalue.Decode(result.Data)
		if decodeErr != nil {
			return nil, decodeErr
		}
		offset := req.Flags["offset"].Int
		limit := effectiveLimit(req)
		return instanceListResult(response, offset, limit, result)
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
	if req.Flags["all"].Bool && paginationFlagsChanged(req) {
		return output.NewError(failure.InvalidPagination, "--all cannot be combined with pagination flags", "Use either --all for the complete list, or pagination flags for one page.")
	}
	return nil
}

func validatePaginationRequest(request map[string]any) error {
	if maxResults, ok := integerRequestValue(request["MaxResults"]); ok && (maxResults < 0 || maxResults > 100) {
		return output.NewError(failure.InvalidPagination, fmt.Sprintf("--max-results/MaxResults must be between 0 and 100 (got %d)", maxResults), "Use a token pagination page size no greater than 100.")
	}
	offsetMode := requestHasAny(request, "Offset", "Limit")
	tokenMode := requestHasAny(request, "MaxResults", "NextToken", "NeedTotalCount")
	if offsetMode && tokenMode {
		return output.NewError(failure.InvalidPagination, "offset pagination cannot be combined with token pagination", "Use --offset/--limit or --max-results/--next-token/--need-total-count, not both.")
	}
	if _, needTotalCount := request["NeedTotalCount"]; needTotalCount && !requestHasAny(request, "MaxResults", "NextToken") {
		return output.NewError(failure.InvalidPagination, "NeedTotalCount requires token pagination", "Include MaxResults or NextToken when requesting NeedTotalCount.")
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
		if req.Flags[name].Changed {
			return true
		}
	}
	return false
}

type instanceListExecutor interface {
	Execute(context.Context, map[string]any) (*command.Result, error)
}

func listAllInstances(ctx context.Context, executor instanceListExecutor, baseRequest map[string]any, deps command.Deps) (*command.Result, error) {
	sp := deps.Spinner()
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
				return pagination.Page[apivalue.Object]{}, client.ClassifyCloudErrorWithConfig(err, deps.Config)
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
				return nil, output.WithContext(client.ClassifyCloudErrorWithConfig(err, deps.Config), map[string]any{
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
		Region: config.Resolve(deps.Config).Region,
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
		items[i] = canonicalData(instance)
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
			renderInstanceList(w, instances, int(response.Int64("TotalCount")), renderOpts)
		},
	}, nil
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

func renderInstanceList(w io.Writer, instances []apivalue.Object, total int, renderOpts listRenderOptions) {
	if len(instances) == 0 {
		fmt.Fprintln(w, "No instances found")
		return
	}

	headers := []string{"ID", "TOOL", "STATUS", "TIMEOUT", "EXPIRES", "MOUNTS", "CREATED"}
	headers = append(headers, sandboxconfig.Headers(false)...)
	if renderOpts.Region != "" {
		headers = append([]string{"REGION"}, headers...)
	}
	rows := make([][]string, len(instances))
	for i, inst := range instances {
		timeout := "-"
		if inst["TimeoutSeconds"] != nil {
			timeout = formatTimeout(uint64(inst.Int64("TimeoutSeconds")))
		}
		expires := timeShort(inst.String("ExpiresAt"))
		rows[i] = []string{
			inst.String("InstanceId"),
			inst.String("ToolName"),
			inst.String("Status"),
			timeout,
			expires,
			mountOptionsSummary(inst.Objects("MountOptions")),
			timeShort(inst.String("CreateTime")),
		}
		rows[i] = append(rows[i], sandboxconfig.Values(inst, false)...)
		if renderOpts.Region != "" {
			rows[i] = append([]string{renderOpts.Region}, rows[i]...)
		}
	}
	textview.PrintTableWithPagination(w, headers, rows, len(instances), total)
}
