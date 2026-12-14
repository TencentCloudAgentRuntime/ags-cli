//go:build preview

package harnesscli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

func TestListAllConcurrentPages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const total = 450
		cp := &listTestControlPlane{
			action: "DescribeHarnessList", limit: allPageLimit,
			pages: map[int]listTestPage{
				0:   harnessListPage(0, 0, 100, total, 0),
				100: harnessListPage(100, 99, 100, total, 40*time.Millisecond),
				200: harnessListPage(200, 199, 100, total, 30*time.Millisecond),
				300: harnessListPage(300, 299, 100, total, 20*time.Millisecond),
				400: harnessListPage(400, 399, 50, total, 10*time.Millisecond),
			},
		}
		result, err := runHarnessList(t, command.Deps{ControlPlane: cp})
		if err != nil {
			t.Fatal(err)
		}
		assertHarnessList(t, result, total-1, "request-400")
		if result.MetaExtra["Action"] != cp.action {
			t.Errorf("MetaExtra = %#v, want action %s", result.MetaExtra, cp.action)
		}
		cp.assertCalls(t, 4, 0, 100, 200, 300, 400)
		if !slices.Equal(cp.completed, []int{0, 400, 300, 200, 100}) {
			t.Errorf("completion order = %v, want pages to finish in reverse order after the first", cp.completed)
		}
	})
}

func TestListAllZeroTotalContinuesUntilShortPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cp := &listTestControlPlane{
			action: "DescribeHarnessList", limit: allPageLimit,
			pages: map[int]listTestPage{
				0:   harnessListPage(0, 0, 100, 0, time.Millisecond),
				100: harnessListPage(100, 100, 100, 0, time.Millisecond),
				200: harnessListPage(200, 200, 3, 0, time.Millisecond),
			},
		}
		result, err := runHarnessList(t, command.Deps{ControlPlane: cp})
		if err != nil {
			t.Fatal(err)
		}
		assertHarnessList(t, result, 203, "request-200")
		cp.assertCalls(t, 1, 0, 100, 200)
	})
}

func TestListAllEmptySet(t *testing.T) {
	cp := &listTestControlPlane{
		action: "DescribeHarnessList", limit: allPageLimit,
		pages: map[int]listTestPage{0: harnessListPage(0, 0, 0, 0, 0)},
	}
	result, err := runHarnessList(t, command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	assertHarnessList(t, result, 0, "request-0")
	if items := result.Data.(map[string]any)["HarnessSet"].([]Item); items != nil {
		t.Errorf("HarnessSet = %#v, want nil slice for JSON null", items)
	}
	cp.assertCalls(t, 1, 0)
}

func TestListAllRetriesRateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lastPage := harnessListPage(100, 100, 1, 101, 0)
		var attempts atomic.Int32
		cp := &listTestControlPlane{
			action: "DescribeHarnessList", limit: allPageLimit,
			pages: map[int]listTestPage{
				0: harnessListPage(0, 0, 100, 101, 0),
				100: func(ctx context.Context) (apivalue.Object, error) {
					if attempts.Add(1) == 1 {
						return nil, &sdkerrors.TencentCloudSDKError{Code: "RequestLimitExceeded", Message: "rate limited"}
					}
					return lastPage(ctx)
				},
			},
		}
		result, err := runHarnessList(t, command.Deps{ControlPlane: cp})
		if err != nil {
			t.Fatal(err)
		}
		assertHarnessList(t, result, 101, "request-100")
		cp.assertCalls(t, 1, 0, 100, 100)
	})
}

func TestListAllCancelsOtherPagesAndPreservesFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		original := output.NewAuthError("UnauthorizedOperation", "permission denied", "Check your permissions.")
		original.Failure.Details = map[string]any{"RequestId": "failed-request"}
		started, canceled := make(chan struct{}), make(chan struct{})
		cp := &listTestControlPlane{
			action: "DescribeHarnessList", limit: allPageLimit,
			pages: map[int]listTestPage{
				0: harnessListPage(0, 0, 100, 250, 0),
				100: func(context.Context) (apivalue.Object, error) {
					select {
					case <-started:
						return nil, original
					case <-time.After(time.Second):
						return nil, errors.New("other page never started")
					}
				},
				200: func(ctx context.Context) (apivalue.Object, error) {
					close(started)
					select {
					case <-ctx.Done():
						close(canceled)
						return nil, ctx.Err()
					case <-time.After(time.Second):
						return nil, errors.New("other page was not canceled")
					}
				},
			},
		}
		result, err := runHarnessList(t, command.Deps{ControlPlane: cp})
		if result != nil || !errors.Is(err, original) {
			t.Fatalf("result = %v, error = %v, want original error", result, err)
		}
		select {
		case <-canceled:
		default:
			t.Error("in-flight page was not canceled")
		}
		got := output.ClassifyError(err)
		if got.Failure.Code != original.Failure.Code || got.Failure.Kind != original.Failure.Kind ||
			got.Failure.Hint != original.Failure.Hint || got.ExitCode != original.ExitCode {
			t.Errorf("classification = %#v, want original %#v", got.Failure, original.Failure)
		}
		want := map[string]any{
			"RequestId": "failed-request", "PagesFetched": 1, "ItemsFetched": 100, "TotalPages": 3, "FailedOffset": 100,
			"FilterHint": "Narrow the query with filter flags or --filters.",
		}
		if !maps.Equal(got.Failure.Details, want) {
			t.Errorf("Details = %#v, want %#v", got.Failure.Details, want)
		}
		cp.assertCalls(t, 2, 0, 100, 200)
	})
}

func TestListAllSpinner(t *testing.T) {
	for _, tc := range []struct {
		name        string
		tty         bool
		withFactory bool
	}{
		{name: "interactive TTY", tty: true, withFactory: true},
		{name: "non-TTY", withFactory: true},
		{name: "silent default", tty: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ios, _, stdout, stderr := iostreams.Test()
				ios.SetStderrTTY(tc.tty)
				cp := &listTestControlPlane{
					action: "DescribeHarnessList", limit: allPageLimit,
					pages: map[int]listTestPage{
						0:   harnessListPage(0, 0, 100, 101, 0),
						100: harnessListPage(100, 100, 1, 101, 800*time.Millisecond),
					},
				}
				deps := command.Deps{ControlPlane: cp, IO: ios}
				if tc.withFactory {
					deps.NewSpinner = func() *progress.Spinner {
						return progress.NewForCLI(ios.ErrOut, false, false, ios.IsStderrTTY(), false)
					}
				}
				result, err := runHarnessList(t, deps)
				if err != nil {
					t.Fatal(err)
				}
				if stdout.Len() != 0 {
					t.Errorf("stdout before rendering = %q", stdout.String())
				}
				result.Text(ios.Out)
				if got := stdout.String(); got != "101 harnesses, first hns-000\n" {
					t.Errorf("stdout = %q, want only the list output", got)
				}
				got := stderr.String()
				if tc.tty && tc.withFactory {
					if !strings.Contains(got, "Fetching harnesses: 100/101") || !strings.HasSuffix(got, "\r\x1b[K") {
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

func runHarnessList(t *testing.T, deps command.Deps) (*command.Result, error) {
	t.Helper()
	api := apicli.APIDescriptor{
		Spec: command.Spec{ID: "harness.list"},
		API:  apicli.APISpec{Action: "DescribeHarnessList"},
	}
	module := Mixed(api, nil, func(ctx context.Context, req command.Request, env Env) (*command.Result, error) {
		return List(ctx, req, env, ListOptions{
			SetField: "HarnessSet", IDField: "HarnessId", ResourceLabel: "harnesses",
			Render: func(w io.Writer, items []Item, total int) {
				fmt.Fprintf(w, "%d harnesses", total)
				if len(items) > 0 {
					fmt.Fprintf(w, ", first %s", items[0].String("HarnessId"))
				}
				fmt.Fprintln(w)
			},
		})
	})
	runtime, err := module.Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	req := command.Request{Flags: map[string]command.FlagValue{
		"all": {Name: "all", Type: command.FlagBool, Changed: true, Bool: true},
	}}
	return runtime.Handler.Run(t.Context(), req)
}

func harnessListPage(offset, start, count, total int, delay time.Duration) listTestPage {
	items := make([]Item, count)
	for i := range items {
		items[i] = Item{"HarnessId": fmt.Sprintf("hns-%03d", start+i)}
	}
	return listPageResponse(map[string]any{
		"HarnessSet": items, "TotalCount": total, "RequestId": fmt.Sprintf("request-%d", offset),
	}, delay)
}

func assertHarnessList(t *testing.T, result *command.Result, wantCount int, wantRequestID string) {
	t.Helper()
	data := result.Data.(map[string]any)
	items := data["HarnessSet"].([]Item)
	if len(items) != wantCount || data["TotalCount"] != wantCount || data["RequestId"] != wantRequestID {
		t.Fatalf("item count = %d, TotalCount = %v, RequestId = %v, want %d items and %s",
			len(items), data["TotalCount"], data["RequestId"], wantCount, wantRequestID)
	}
	for i, item := range items {
		if want := fmt.Sprintf("hns-%03d", i); item.String("HarnessId") != want {
			t.Fatalf("item %d = %q, want %q", i, item.String("HarnessId"), want)
		}
	}
}

type listTestPage func(context.Context) (apivalue.Object, error)

func listPageResponse(response map[string]any, delay time.Duration) listTestPage {
	return func(context.Context) (apivalue.Object, error) {
		time.Sleep(delay)
		return response, nil
	}
}

type listTestControlPlane struct {
	mu          sync.Mutex
	action      string
	limit       int
	pageLimits  map[int]int
	pages       map[int]listTestPage
	requests    []map[string]any
	completed   []int
	inFlight    int
	maxInFlight int
}

func (cp *listTestControlPlane) Call(ctx context.Context, action string, request map[string]any) (apivalue.Object, error) {
	offset, ok := request["Offset"].(int)
	page := cp.pages[offset]
	limit := cp.limit
	if pageLimit, exists := cp.pageLimits[offset]; exists {
		limit = pageLimit
	}
	if action != cp.action || !ok || page == nil || request["Limit"] != limit {
		return nil, fmt.Errorf("unexpected API call: %s %#v", action, request)
	}
	cp.mu.Lock()
	cp.requests = append(cp.requests, maps.Clone(request))
	cp.inFlight++
	cp.maxInFlight = max(cp.maxInFlight, cp.inFlight)
	cp.mu.Unlock()
	defer func() {
		cp.mu.Lock()
		defer cp.mu.Unlock()
		cp.inFlight--
		cp.completed = append(cp.completed, offset)
	}()
	return page(ctx)
}

func (cp *listTestControlPlane) assertCalls(t *testing.T, peak int, wantOffsets ...int) {
	t.Helper()
	offsets := make([]int, len(cp.requests))
	for i, request := range cp.requests {
		offsets[i] = request["Offset"].(int)
	}
	if cp.maxInFlight != peak || !slices.Equal(slices.Sorted(slices.Values(offsets)), wantOffsets) {
		t.Errorf("page offsets = %v, peak concurrency = %d, want offsets %v and peak %d", offsets, cp.maxInFlight, wantOffsets, peak)
	}
	if peak == 1 && !slices.Equal(offsets, wantOffsets) {
		t.Errorf("serial offsets = %v, want %v", offsets, wantOffsets)
	}
}
