package instance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
)

type instancePageFunc func(context.Context) (any, error)

type fakeListMixedControlPlane struct {
	mu                sync.Mutex
	action            string
	request           map[string]any
	requests          []map[string]any
	response          any
	responses         []any
	responsesByOffset map[int]instancePageFunc
	inFlight          int
	maxInFlight       int
	completedOffsets  []int
}

func (f *fakeListMixedControlPlane) Call(ctx context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.mu.Lock()
	f.action = action
	f.request = maps.Clone(request)
	f.requests = append(f.requests, f.request)
	if f.responsesByOffset != nil {
		offset, ok := request["Offset"].(int)
		page := f.responsesByOffset[offset]
		if !ok || page == nil {
			f.mu.Unlock()
			return nil, fmt.Errorf("unexpected page request: %#v", request)
		}
		f.inFlight++
		f.maxInFlight = max(f.maxInFlight, f.inFlight)
		f.mu.Unlock()
		defer func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.inFlight--
			f.completedOffsets = append(f.completedOffsets, offset)
		}()
		value, err := page(ctx)
		if err != nil {
			return nil, err
		}
		return apivalue.Decode(value)
	}
	defer f.mu.Unlock()
	if len(f.responses) > 0 {
		response := f.responses[0]
		f.responses = f.responses[1:]
		return apivalue.Decode(response)
	}
	if f.response != nil {
		return apivalue.Decode(f.response)
	}
	return map[string]any{"ok": true}, nil
}

func TestListBuildsAndRendersInstanceList(t *testing.T) {
	id := "ins-unit"
	toolName := "tool"
	status := "RUNNING"
	created := "2026-05-21T10:00:00Z"
	expires := "2026-05-21T11:00:00Z"
	timeout := uint64(300)
	total := int64(2)
	mountName := "workspace"
	cp := &fakeListMixedControlPlane{response: apivalue.Object{
		"TotalCount": total,
		"InstanceSet": []apivalue.Object{{
			"InstanceId":     id,
			"ToolName":       toolName,
			"Status":         status,
			"CreateTime":     created,
			"ExpiresAt":      expires,
			"TimeoutSeconds": timeout,
			"MountOptions":   []apivalue.Object{{"Name": mountName}},
		}},
	}}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: validFlags()})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "DescribeSandboxInstanceList" || cp.request["Limit"] != 20 {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
	data := result.Data.(map[string]any)
	items := data["Items"].([]map[string]any)
	if len(items) != 1 || items[0]["InstanceId"] != id {
		t.Fatalf("items = %#v", items)
	}
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), id) || !strings.Contains(text.String(), "workspace") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestListRendersEmptyInstanceList(t *testing.T) {
	total := int64(0)
	cp := &fakeListMixedControlPlane{response: apivalue.Object{"TotalCount": total}}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: validFlags()})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "No instances found") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestListUsesDefaultLimitWhenUnset(t *testing.T) {
	total := int64(0)
	cp := &fakeListMixedControlPlane{response: apivalue.Object{"TotalCount": total}}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Flags: map[string]command.FlagValue{
			"offset": {Name: "offset", Type: command.FlagInt, Int: 0},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if _, ok := cp.request["Limit"]; ok {
		t.Fatalf("Limit = %#v, want omitted", cp.request["Limit"])
	}
	pagination := result.Data.(map[string]any)["Pagination"].(map[string]any)
	if _, ok := pagination["Limit"]; ok {
		t.Fatalf("Pagination limit = %#v, want omitted", pagination["Limit"])
	}
}

func TestListAllowsZeroLimit(t *testing.T) {
	total := int64(0)
	cp := &fakeListMixedControlPlane{response: apivalue.Object{"TotalCount": total}}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Flags: map[string]command.FlagValue{
			"offset": {Name: "offset", Type: command.FlagInt, Int: 0, Changed: true},
			"limit":  {Name: "limit", Type: command.FlagInt, Int: 0, Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if got := cp.request["Limit"]; got != 0 {
		t.Fatalf("Limit = %#v, want 0", got)
	}
	pagination := result.Data.(map[string]any)["Pagination"].(map[string]any)
	if got := pagination["Limit"]; got != 0 {
		t.Fatalf("Pagination limit = %#v, want 0", got)
	}
}

func TestListBuildsTokenPaginationRequestAndPreservesCursor(t *testing.T) {
	total := int64(2)
	nextToken := "next-page"
	cp := &fakeListMixedControlPlane{response: apivalue.Object{
		"TotalCount": total,
		"NextToken":  nextToken,
	}}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"max-results":      {Name: "max-results", Type: command.FlagInt, Int: 10, Changed: true},
		"next-token":       {Name: "next-token", Type: command.FlagString, String: "current-page", Changed: true},
		"need-total-count": {Name: "need-total-count", Type: command.FlagBool, Bool: true, Changed: true},
	}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.request["MaxResults"] != 10 || cp.request["NextToken"] != "current-page" || cp.request["NeedTotalCount"] != true {
		t.Fatalf("request = %#v", cp.request)
	}
	pagination := result.Data.(map[string]any)["Pagination"].(map[string]any)
	if pagination["NextCursor"] != nextToken {
		t.Fatalf("NextCursor = %#v, want %q", pagination["NextCursor"], nextToken)
	}
	if _, duplicated := result.Data.(map[string]any)["NextToken"]; duplicated {
		t.Fatalf("result duplicated normalized NextToken: %#v", result.Data)
	}
}

func TestListAcceptsTokenPaginationRequestJSON(t *testing.T) {
	cp := &fakeListMixedControlPlane{response: apivalue.Object{}}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"request": {Name: "request", Type: command.FlagString, String: `{"MaxResults":25,"NeedTotalCount":true}`, Changed: true},
	}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.request["MaxResults"] != json.Number("25") || cp.request["NeedTotalCount"] != true {
		t.Fatalf("request = %#v", cp.request)
	}
}

func TestListListAllFetchesEveryPage(t *testing.T) {
	total := int64(allPageLimit + 1)
	firstPage := make([]apivalue.Object, allPageLimit)
	for i := range firstPage {
		id := "ins-page-1"
		firstPage[i] = apivalue.Object{"InstanceId": id}
	}
	secondID := "ins-page-2"
	cp := &fakeListMixedControlPlane{responses: []any{
		apivalue.Object{
			"TotalCount":  total,
			"InstanceSet": firstPage,
		},
		apivalue.Object{
			"TotalCount":  total,
			"InstanceSet": []apivalue.Object{{"InstanceId": secondID}},
		},
	}}
	runtime, err := listDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: withFlag(validFlagsWithoutPagination(), "all", command.FlagValue{Name: "all", Type: command.FlagBool, Bool: true, Changed: true})})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if len(cp.requests) != 2 {
		t.Fatalf("requests = %#v, want 2 calls", cp.requests)
	}
	if cp.requests[0]["Offset"] != 0 || cp.requests[0]["Limit"] != allPageLimit {
		t.Fatalf("first request = %#v", cp.requests[0])
	}
	if cp.requests[1]["Offset"] != allPageLimit || cp.requests[1]["Limit"] != allPageLimit {
		t.Fatalf("second request = %#v", cp.requests[1])
	}
	items := result.Data.(map[string]any)["Items"].([]map[string]any)
	if len(items) != allPageLimit+1 || items[allPageLimit]["InstanceId"] != secondID {
		t.Fatalf("items = %#v", items)
	}
	if items[0]["Region"] == "" {
		t.Fatalf("Region not set in item: %#v", items[0])
	}
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "REGION") || !strings.Contains(text.String(), secondID) {
		t.Fatalf("text = %q", text.String())
	}
}

func TestListRejectsInvalidListFlags(t *testing.T) {
	runtime, err := listDef().Build(command.Deps{ControlPlane: &fakeListMixedControlPlane{}})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	for _, tc := range []struct {
		name  string
		flags map[string]command.FlagValue
		want  string
	}{
		{name: "offset", flags: withFlag(validFlags(), "offset", command.FlagValue{Name: "offset", Type: command.FlagInt, Int: -1, Changed: true}), want: "offset"},
		{name: "limit", flags: withFlag(validFlags(), "limit", command.FlagValue{Name: "limit", Type: command.FlagInt, Int: -1, Changed: true}), want: "limit"},
		{name: "all with offset", flags: withFlag(withFlag(validFlags(), "all", command.FlagValue{Name: "all", Type: command.FlagBool, Bool: true, Changed: true}), "offset", command.FlagValue{Name: "offset", Type: command.FlagInt, Int: 1, Changed: true}), want: "--all"},
		{name: "negative max results", flags: withFlag(validFlagsWithoutPagination(), "max-results", command.FlagValue{Name: "max-results", Type: command.FlagInt, Int: -1, Changed: true}), want: "max-results"},
		{name: "oversized max results", flags: withFlag(validFlagsWithoutPagination(), "max-results", command.FlagValue{Name: "max-results", Type: command.FlagInt, Int: 101, Changed: true}), want: "max-results"},
		{name: "mixed modes", flags: withFlag(validFlags(), "max-results", command.FlagValue{Name: "max-results", Type: command.FlagInt, Int: 10, Changed: true}), want: "cannot be combined"},
		{name: "total without token mode", flags: withFlag(validFlagsWithoutPagination(), "need-total-count", command.FlagValue{Name: "need-total-count", Type: command.FlagBool, Bool: true, Changed: true}), want: "requires token pagination"},
		{name: "all with token mode", flags: withFlag(withFlag(validFlagsWithoutPagination(), "all", command.FlagValue{Name: "all", Type: command.FlagBool, Bool: true, Changed: true}), "max-results", command.FlagValue{Name: "max-results", Type: command.FlagInt, Int: 10, Changed: true}), want: "--all"},
		{name: "request mixes modes", flags: map[string]command.FlagValue{"request": {Name: "request", Type: command.FlagString, String: `{"Offset":0,"MaxResults":10}`, Changed: true}}, want: "cannot be combined"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runtime.Handler.Run(context.Background(), command.Request{Flags: tc.flags})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func validFlagsWithoutPagination() map[string]command.FlagValue {
	return map[string]command.FlagValue{
		"offset": {Name: "offset", Type: command.FlagInt, Int: 0},
		"limit":  {Name: "limit", Type: command.FlagInt, Int: 0},
	}
}

func validFlags() map[string]command.FlagValue {
	return map[string]command.FlagValue{
		"offset": {Name: "offset", Type: command.FlagInt, Int: 0, Changed: true},
		"limit":  {Name: "limit", Type: command.FlagInt, Int: 20, Changed: true},
	}
}

func withFlag(flags map[string]command.FlagValue, name string, value command.FlagValue) map[string]command.FlagValue {
	out := map[string]command.FlagValue{}
	for k, v := range flags {
		out[k] = v
	}
	out[name] = value
	return out
}

type instanceListExecutorFunc func(context.Context, map[string]any) (*command.Result, error)

func (f instanceListExecutorFunc) Execute(ctx context.Context, request map[string]any) (*command.Result, error) {
	return f(ctx, request)
}

func TestListAllInstancesOrdersConcurrentPagesAndKeepsMetadata(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const total = 550
		cp := &fakeListMixedControlPlane{responsesByOffset: instancePages(total, total)}
		executor := apicli.NewExecutor(apicli.BindingFor("instance.list"), cp)
		withMetadata := instanceListExecutorFunc(func(ctx context.Context, req map[string]any) (*command.Result, error) {
			result, err := executor.Execute(ctx, req)
			if err != nil {
				return nil, err
			}
			offset := req["Offset"].(int)
			result.MetaExtra["PageOffset"] = offset
			result.Warnings = []string{fmt.Sprintf("warning-%d", offset)}
			return result, nil
		})
		result, err := listAllInstances(t.Context(), withMetadata, map[string]any{"ToolId": "tool-1"}, command.Deps{})
		if err != nil {
			t.Fatal(err)
		}
		data := assertInstanceList(t, result, total, total)
		if data["RequestId"] != "request-500" {
			t.Errorf("RequestId = %v, want request-500", data["RequestId"])
		}
		if result.MetaExtra["PageOffset"] != 0 || result.MetaExtra["Action"] != "DescribeSandboxInstanceList" ||
			!slices.Equal(result.Warnings, []string{"warning-0"}) {
			t.Errorf("first page metadata lost: MetaExtra = %#v, Warnings = %v", result.MetaExtra, result.Warnings)
		}
		assertInstancePages(t, cp, 4, 0, 100, 200, 300, 400, 500)
		if slices.IsSorted(cp.completedOffsets) {
			t.Errorf("completion order = %v, want out-of-order pages", cp.completedOffsets)
		}
		for _, request := range cp.requests {
			if request["ToolId"] != "tool-1" {
				t.Errorf("ToolId lost in request: %#v", request)
			}
		}
	})
}

func TestListListAllInstanceFilters(t *testing.T) {
	const unhealthy = `[{"Name":"ToolName","Values":["demo"]},{"Name":"Status","Values":["UNHEALTHY"]}]`
	const runningAndUnhealthy = `[{"Name":"Status","Values":["RUNNING","UNHEALTHY"]}]`
	for _, tc := range []struct {
		name        string
		filters     string
		instanceIDs int
		pages       map[int]instancePageFunc
		peak        int
		offsets     []int
		wantItems   int
		wantTotal   int
	}{
		{
			name: "oversized unhealthy page", filters: unhealthy,
			pages: map[int]instancePageFunc{0: instancePage(0, 150, 0, 0)},
			peak:  1, offsets: []int{0}, wantItems: 150, wantTotal: 150,
		},
		{
			name: "full unhealthy page without total", filters: unhealthy,
			pages: map[int]instancePageFunc{0: instancePage(0, 100, 0, 0)},
			peak:  1, offsets: []int{0}, wantItems: 100, wantTotal: 100,
		},
		{
			name: "running and unhealthy paginate concurrently", filters: runningAndUnhealthy,
			pages: instancePages(350, 350), peak: 3, offsets: []int{0, 100, 200, 300}, wantItems: 350, wantTotal: 350,
		},
		{
			name: "up to one page of instance IDs", instanceIDs: 100,
			pages: map[int]instancePageFunc{0: instancePage(0, 100, 0, 0)},
			peak:  1, offsets: []int{0}, wantItems: 100, wantTotal: 100,
		},
		{
			name: "zero total continues serially", pages: instancePages(250, 0),
			peak: 1, offsets: []int{0, 100, 200}, wantItems: 250, wantTotal: 250,
		},
		{
			name: "full final planned page without total",
			pages: map[int]instancePageFunc{
				0:   instancePage(0, 100, 200, 0),
				100: instancePage(100, 100, 0, 0),
				200: instancePage(200, 1, 0, 0),
			},
			peak: 1, offsets: []int{0, 100, 200}, wantItems: 201, wantTotal: 200,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				flags := instanceAllFlags()
				if tc.filters != "" {
					flags["filters"] = command.FlagValue{Type: command.FlagString, String: tc.filters, Changed: true}
				}
				if tc.instanceIDs != 0 {
					ids := make([]string, tc.instanceIDs)
					for i := range ids {
						ids[i] = testInstanceID(i)
					}
					flags["instance-ids"] = command.FlagValue{Type: command.FlagStringArray, Strings: ids, Changed: true}
				}
				cp := &fakeListMixedControlPlane{responsesByOffset: tc.pages}
				result, err := runInstanceList(t, command.Deps{ControlPlane: cp}, flags)
				if err != nil {
					t.Fatal(err)
				}
				assertInstanceList(t, result, tc.wantItems, tc.wantTotal)
				assertInstancePages(t, cp, tc.peak, tc.offsets...)
				if tc.instanceIDs != 0 {
					want := flags["instance-ids"].Strings
					if got := cp.requests[0]["InstanceIds"].([]string); !slices.Equal(got, want) {
						t.Errorf("InstanceIds = %v, want %v", got, want)
					}
				}
			})
		})
	}
}

func TestListAllRejectsEmptyInstanceID(t *testing.T) {
	cp := &fakeListMixedControlPlane{}
	flags := instanceAllFlags()
	flags["instance-ids"] = command.FlagValue{Type: command.FlagStringArray, Strings: []string{""}, Changed: true}
	_, err := runInstanceList(t, command.Deps{ControlPlane: cp}, flags)
	if err == nil || output.ClassifyError(err).Failure.Code != "INVALID_USAGE" {
		t.Errorf("got %v, want INVALID_USAGE", err)
	}
	if len(cp.requests) != 0 {
		t.Errorf("unexpected control plane requests: %#v", cp.requests)
	}
}

func TestListListAllChunksInstanceIDs(t *testing.T) {
	const count = 150
	ids := make([]string, count)
	for i := range ids {
		ids[i] = testInstanceID(i)
	}
	// Repeat an ID across the chunk boundary.
	for i := allPageLimit; i < len(ids); i++ {
		ids[i] = testInstanceID(i - 1)
	}
	first, _ := instancePage(0, allPageLimit, allPageLimit, 0)(t.Context())
	last, _ := instancePage(allPageLimit-1, count-allPageLimit, count-allPageLimit, 0)(t.Context())
	cp := &fakeListMixedControlPlane{responses: []any{first, last}}
	flags := instanceAllFlags()
	flags["instance-ids"] = command.FlagValue{Type: command.FlagStringArray, Strings: ids, Changed: true}
	result, err := runInstanceList(t, command.Deps{ControlPlane: cp}, flags)
	if err != nil {
		t.Fatal(err)
	}
	data := assertInstanceList(t, result, count-1, count-1)
	if data["RequestId"] != "request-99" {
		t.Errorf("RequestId = %v, want request-99", data["RequestId"])
	}
	if len(cp.requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(cp.requests))
	}
	for i, wantIDs := range [][]string{ids[:allPageLimit], ids[allPageLimit:]} {
		req := cp.requests[i]
		if req["Offset"] != 0 || req["Limit"] != allPageLimit || !slices.Equal(req["InstanceIds"].([]string), wantIDs) {
			t.Errorf("batch %d request = %#v, want offset 0, limit %d and IDs %v", i, req, allPageLimit, wantIDs)
		}
	}
}

func TestListAllInstanceIDsRetriesAndAnnotatesBatchFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ids := make([]string, 2*allPageLimit+1)
		for i := range ids {
			ids[i] = testInstanceID(i)
		}
		ids[allPageLimit] = ids[allPageLimit-1]
		denied := sdkerrors.NewTencentCloudSDKError("UnauthorizedOperation", "permission denied", "failed-batch")
		var sizes []int
		executor := instanceListExecutorFunc(func(ctx context.Context, request map[string]any) (*command.Result, error) {
			if request["Offset"] != 0 {
				t.Errorf("request offset = %v, want 0", request["Offset"])
			}
			sizes = append(sizes, len(request["InstanceIds"].([]string)))
			switch len(sizes) {
			case 1:
				data, err := instancePage(0, allPageLimit, allPageLimit, 0)(ctx)
				return &command.Result{Data: data}, err
			case 2:
				data, err := instancePage(allPageLimit-1, allPageLimit, allPageLimit, 0)(ctx)
				return &command.Result{Data: data}, err
			case 3:
				return nil, sdkerrors.NewTencentCloudSDKError("RequestLimitExceeded", "rate limited", "retry-batch")
			default:
				return nil, denied
			}
		})
		result, err := listAllInstances(t.Context(), executor, map[string]any{"InstanceIds": ids}, command.Deps{})
		if result != nil || !errors.Is(err, denied) || !slices.Equal(sizes, []int{allPageLimit, allPageLimit, 1, 1}) {
			t.Fatalf("result = %v, err = %v, request sizes = %v", result, err, sizes)
		}
		failure := output.ClassifyError(err).Failure
		want := map[string]any{
			"RequestId":    "failed-batch",
			"PagesFetched": 2,
			"ItemsFetched": 2 * allPageLimit,
			"TotalPages":   3,
			"FailedBatch":  3,
			"FilterHint":   "Narrow the query with --tool-id, --filters, or --instance-ids.",
		}
		if failure.Code != "UnauthorizedOperation" || !maps.Equal(failure.Details, want) {
			t.Fatalf("failure = %+v, want original cloud error with pagination details %v", failure, want)
		}
	})
}

func TestListAllInstanceIDsSharesDelayedSpinner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ids := make([]string, 2*allPageLimit+1)
		for i := range ids {
			ids[i] = testInstanceID(i)
		}
		var stderr bytes.Buffer
		sp := progress.NewForCLI(&stderr, false, false, true, false)
		fetched := 0
		executor := instanceListExecutorFunc(func(ctx context.Context, request map[string]any) (*command.Result, error) {
			count := len(request["InstanceIds"].([]string))
			data, err := instancePage(fetched, count, count, 300*time.Millisecond)(ctx)
			fetched += count
			return &command.Result{Data: data}, err
		})
		result, err := listAllInstances(t.Context(), executor, map[string]any{"InstanceIds": ids}, command.Deps{NewSpinner: func() *progress.Spinner { return sp }})
		if err != nil {
			t.Fatal(err)
		}
		assertInstanceList(t, result, len(ids), len(ids))

		got := stderr.String()
		for _, want := range []string{"Fetching instances: 100 fetched (batch 1/3)...", "Fetching instances: 200 fetched (batch 2/3)..."} {
			if !strings.Contains(got, want) {
				t.Errorf("stderr = %q, want progress %q", got, want)
			}
		}
		if !strings.HasSuffix(got, "\r\033[K") {
			t.Errorf("stderr = %q, want the spinner line cleared before return", got)
		}
		time.Sleep(200 * time.Millisecond)
		synctest.Wait()
		if stderr.String() != got {
			t.Errorf("stderr changed after return: %q", stderr.String())
		}
	})
}

func TestInstanceIDCount(t *testing.T) {
	for _, tt := range []struct {
		ids  any
		want int
	}{
		{ids: []string{}},
		{ids: []string{"ins-1"}, want: 1},
		{ids: []any{"ins-1", "ins-2"}, want: 2},
	} {
		if got := instanceIDCount(map[string]any{"InstanceIds": tt.ids}); got != tt.want {
			t.Errorf("instanceIDCount(%v) = %d, want %d", tt.ids, got, tt.want)
		}
	}
}

func TestHasStandaloneUnhealthyStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  map[string]any
		want bool
	}{
		{name: "typed filters and values", req: map[string]any{"Filters": []map[string]any{
			{"Name": "StAtUs", "Values": []string{" unhealthy "}},
		}}, want: true},
		{name: "status values union across filters", req: map[string]any{"Filters": []any{
			map[string]any{"Name": "Status", "Values": []any{"unhealthy"}},
			map[string]any{"Name": "STATUS", "Values": []any{"running "}},
		}}},
		{name: "running in a different filter does not count", req: map[string]any{"Filters": []any{
			map[string]any{"Name": "ToolName", "Values": []any{"RUNNING"}},
			map[string]any{"Name": "Status", "Values": []any{"UNHEALTHY"}},
		}}, want: true},
		{name: "non-string status value", req: map[string]any{"Filters": []any{
			map[string]any{"Name": "Status", "Values": []any{"RUNNING", "UNHEALTHY", 1}},
		}}},
		{name: "paused and unhealthy", req: map[string]any{"Filters": []any{
			map[string]any{"Name": "Status", "Values": []any{"PAUSED", "UNHEALTHY"}},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasStandaloneUnhealthyStatus(tc.req); got != tc.want {
				t.Errorf("hasStandaloneUnhealthyStatus(%#v) = %v, want %v", tc.req, got, tc.want)
			}
		})
	}
}

func TestListListAllRetriesRateLimitedPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const total = 101
		pages := instancePages(total, total)
		lastPage := pages[100]
		var attempts atomic.Int32
		pages[100] = func(ctx context.Context) (any, error) {
			if attempts.Add(1) == 1 {
				return nil, &sdkerrors.TencentCloudSDKError{Code: "RequestLimitExceeded", Message: "rate limited"}
			}
			return lastPage(ctx)
		}
		cp := &fakeListMixedControlPlane{responsesByOffset: pages}
		result, err := runInstanceList(t, command.Deps{ControlPlane: cp}, instanceAllFlags())
		if err != nil {
			t.Fatal(err)
		}
		assertInstanceList(t, result, total, total)
		assertInstancePages(t, cp, 1, 0, 100, 100)
	})
}

func TestListListAllPreservesPageError(t *testing.T) {
	original := output.NewCLIError(&output.Failure{
		Code: "ResourceNotFound.SandboxInstance", Kind: output.KindNotFound, Message: "instance disappeared", Hint: "Check the instance ID.",
	})
	original.Failure.Details = map[string]any{"RequestId": "failed-request"}
	cp := &fakeListMixedControlPlane{responsesByOffset: map[int]instancePageFunc{
		0: instancePage(0, 100, 101, 0),
		100: func(context.Context) (any, error) {
			return nil, original
		},
	}}
	result, err := runInstanceList(t, command.Deps{ControlPlane: cp}, instanceAllFlags())
	if result != nil || !errors.Is(err, original) {
		t.Fatalf("result = %v, error = %v, want original error", result, err)
	}
	got := output.ClassifyError(err)
	if got.Failure.Code != original.Failure.Code || got.Failure.Kind != original.Failure.Kind ||
		got.Failure.Hint != original.Failure.Hint || got.ExitCode != original.ExitCode {
		t.Errorf("classification = %#v, want original %#v", got.Failure, original.Failure)
	}
	want := map[string]any{
		"RequestId": "failed-request", "PagesFetched": 1, "ItemsFetched": 100, "TotalPages": 2, "FailedOffset": 100,
		"FilterHint": "Narrow the query with --tool-id, --filters, or --instance-ids.",
	}
	if !maps.Equal(got.Failure.Details, want) {
		t.Errorf("Details = %#v, want %#v", got.Failure.Details, want)
	}
	assertInstancePages(t, cp, 1, 0, 100)
}

func TestListListAllSpinner(t *testing.T) {
	for _, tc := range []struct {
		name        string
		tty         bool
		withFactory bool
	}{
		{name: "interactive TTY", tty: true, withFactory: true},
		{name: "non-TTY", withFactory: true},
		{name: "no spinner factory", tty: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ios, _, stdout, stderr := iostreams.Test()
				ios.SetStderrTTY(tc.tty)
				cp := &fakeListMixedControlPlane{responsesByOffset: map[int]instancePageFunc{
					0: instancePage(0, 100, 101, 0), 100: instancePage(100, 1, 101, 800*time.Millisecond),
				}}
				deps := command.Deps{ControlPlane: cp, IO: ios}
				if tc.withFactory {
					deps.NewSpinner = func() *progress.Spinner {
						return progress.NewForCLI(ios.ErrOut, false, false, ios.IsStderrTTY(), false)
					}
				}
				result, err := runInstanceList(t, deps, instanceAllFlags())
				if err != nil {
					t.Fatal(err)
				}
				if stdout.Len() != 0 {
					t.Errorf("stdout before rendering = %q", stdout.String())
				}
				result.Text(ios.Out)
				if got := stdout.String(); !strings.Contains(got, testInstanceID(100)) || strings.ContainsAny(got, "\r\x1b") {
					t.Errorf("stdout did not contain a clean result: %q", got)
				}
				got := stderr.String()
				if tc.tty && tc.withFactory {
					if !strings.Contains(got, "Fetching instances: 100/101") || !strings.HasSuffix(got, "\r\x1b[K") {
						t.Errorf("stderr = %q, want pagination progress followed by terminal cleanup", got)
					}
				} else if got != "" {
					t.Errorf("stderr = %q, want no output", got)
				}
				time.Sleep(200 * time.Millisecond)
				synctest.Wait()
				if stderr.String() != got {
					t.Errorf("stderr changed after rendering: %q", stderr.String())
				}
			})
		})
	}
}

func TestListListAllConflictsWithRequest(t *testing.T) {
	for _, tc := range []struct {
		name string
		all  bool
		raw  string
	}{
		{name: "offset pagination", all: true, raw: `{"Offset":10}`},
		{name: "token pagination", all: true, raw: `{"MaxResults":10}`},
		{name: "explicit false", raw: `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeListMixedControlPlane{}
			flags := validFlagsWithoutPagination()
			flags["all"] = command.FlagValue{Name: "all", Type: command.FlagBool, Bool: tc.all, Changed: true}
			flags["request"] = command.FlagValue{Name: "request", Type: command.FlagString, String: tc.raw, Changed: true}
			result, err := runInstanceList(t, command.Deps{ControlPlane: cp}, flags)
			if err == nil || result != nil {
				t.Fatalf("result = %v, error = %v, want usage error", result, err)
			}
			classified := output.ClassifyError(err)
			if classified.Failure.Code != "REQUEST_FLAG_CONFLICT" || classified.Failure.Kind != output.KindUsage ||
				classified.Failure.Message != "--request cannot be combined with --all" || classified.ExitCode != output.ExitUsage {
				t.Errorf("failure = %#v, exit code = %d", classified.Failure, classified.ExitCode)
			}
			if len(cp.requests) != 0 {
				t.Errorf("requests = %#v, want validation before API calls", cp.requests)
			}
		})
	}
}

func instanceAllFlags() map[string]command.FlagValue {
	return withFlag(validFlagsWithoutPagination(), "all", command.FlagValue{Name: "all", Type: command.FlagBool, Bool: true, Changed: true})
}

func runInstanceList(t *testing.T, deps command.Deps, flags map[string]command.FlagValue) (*command.Result, error) {
	t.Helper()
	runtime, err := listDef().Build(deps)
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	return runtime.Handler.Run(t.Context(), command.Request{Flags: flags})
}

func instancePages(count, total int) map[int]instancePageFunc {
	pages := make(map[int]instancePageFunc)
	for offset := 0; offset < count; offset += allPageLimit {
		pages[offset] = instancePage(offset, min(allPageLimit, count-offset), total, time.Duration(count-offset)*time.Millisecond)
	}
	return pages
}

func instancePage(start, count, total int, delay time.Duration) instancePageFunc {
	return func(context.Context) (any, error) {
		time.Sleep(delay)
		items := make([]map[string]any, count)
		for i := range items {
			items[i] = map[string]any{"InstanceId": testInstanceID(start + i)}
		}
		return map[string]any{
			"InstanceSet": items, "TotalCount": total, "RequestId": fmt.Sprintf("request-%d", start),
		}, nil
	}
}

func testInstanceID(index int) string { return fmt.Sprintf("ins-%03d", index) }

func assertInstanceList(t *testing.T, result *command.Result, count, total int) map[string]any {
	t.Helper()
	data := result.Data.(map[string]any)
	items := data["Items"].([]map[string]any)
	if len(items) != count {
		t.Fatalf("item count = %d, want %d", len(items), count)
	}
	for i, item := range items {
		if want := testInstanceID(i); item["InstanceId"] != want {
			t.Fatalf("item %d = %v, want %s", i, item["InstanceId"], want)
		}
	}
	wantPagination := map[string]any{"Offset": 0, "Limit": allPageLimit, "Total": total, "NextCursor": nil}
	if got := data["Pagination"].(map[string]any); !maps.Equal(got, wantPagination) {
		t.Errorf("Pagination = %#v, want %#v", got, wantPagination)
	}
	return data
}

func assertInstancePages(t *testing.T, cp *fakeListMixedControlPlane, peak int, wantOffsets ...int) {
	t.Helper()
	var offsets []int
	for _, request := range cp.requests {
		offsets = append(offsets, request["Offset"].(int))
		if request["Limit"] != allPageLimit {
			t.Errorf("Limit = %v, want %d", request["Limit"], allPageLimit)
		}
	}
	if cp.maxInFlight != peak || !slices.Equal(slices.Sorted(slices.Values(offsets)), wantOffsets) {
		t.Errorf("page offsets = %v, peak concurrency = %d, want offsets %v and peak %d", offsets, cp.maxInFlight, wantOffsets, peak)
	}
	if peak == 1 && !slices.Equal(offsets, wantOffsets) {
		t.Errorf("serial offsets = %v, want %v", offsets, wantOffsets)
	}
}
