package pagination

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

func TestFetchAllSinglePage(t *testing.T) {
	for _, tt := range []struct {
		name  string
		items []int
		total int64
	}{
		{name: "empty", total: 100},
		{name: "short unknown total", items: []int{1}},
		{name: "exact total", items: []int{1, 2}, total: 2},
		{name: "oversized", items: []int{1, 2, 3}, total: 100},
		{name: "negative total", items: []int{1}, total: -1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var offsets []int
			got, err := FetchAll(t.Context(), func(_ context.Context, offset, limit int) (Page[int], error) {
				offsets = append(offsets, offset)
				if offset != 0 || limit != 2 {
					return Page[int]{}, fmt.Errorf("unexpected offset=%d, limit=%d", offset, limit)
				}
				return Page[int]{Items: tt.items, TotalCount: tt.total, Meta: "first"}, nil
			}, Options[int]{PageLimit: 2})
			if err != nil {
				t.Fatal(err)
			}
			wantTotal := max(0, tt.total)
			if len(tt.items) == 0 {
				wantTotal = 0
			}
			if !slices.Equal(offsets, []int{0}) || !slices.Equal(got.Items, tt.items) || got.TotalCount != wantTotal ||
				got.PagesFetched != 1 || got.FirstMeta != "first" || got.LastMeta != "first" {
				t.Fatalf("offsets = %v, result = %+v", offsets, got)
			}
		})
	}
}

func TestFetchAllSinglePageOnlyBypassesPageLimit(t *testing.T) {
	got, err := FetchAll(t.Context(), func(_ context.Context, offset, limit int) (Page[int], error) {
		if offset != 0 || limit != 2 {
			return Page[int]{}, fmt.Errorf("unexpected offset=%d, limit=%d", offset, limit)
		}
		return Page[int]{Items: []int{1, 2}, TotalCount: 5000, Meta: "first"}, nil
	}, Options[int]{PageLimit: 2, MaxPages: 1, SinglePageOnly: true})
	if err != nil || !slices.Equal(got.Items, []int{1, 2}) || got.TotalCount != 5000 ||
		got.PagesFetched != 1 || got.FirstMeta != "first" || got.LastMeta != "first" {
		t.Fatalf("FetchAll = %+v, %v", got, err)
	}
}

func TestFetchAllWithShortPagesAndMissingTotals(t *testing.T) {
	const limit = 100
	type pageSpec struct {
		offset, limit, count int
		total                int64
	}
	for _, tt := range []struct {
		name        string
		pages       []pageSpec
		concurrency int
		wantCount   int
		wantTotal   int64
	}{
		{
			name: "short middle page",
			pages: []pageSpec{
				{0, limit, 100, 250}, {100, limit, 50, 250}, {150, 50, 50, 250}, {200, limit, 50, 250},
			},
			wantCount: 250, wantTotal: 250,
		},
		{
			name: "short gap response",
			pages: []pageSpec{
				{0, limit, 100, 250}, {100, limit, 50, 250}, {150, 50, 30, 250},
				{180, 20, 20, 250}, {200, limit, 50, 250},
			},
			wantCount: 250, wantTotal: 250,
		},
		{
			name: "short first page",
			pages: []pageSpec{
				{0, limit, 50, 250}, {50, limit, 50, 250}, {100, limit, 50, 250},
				{150, limit, 50, 250}, {200, limit, 50, 250},
			},
			wantCount: 250, wantTotal: 250,
		},
		{
			name: "short final planned page",
			pages: []pageSpec{
				{0, limit, 100, 250}, {100, limit, 100, 250}, {200, limit, 30, 250}, {230, limit, 20, 250},
			},
			wantCount: 250, wantTotal: 250,
		},
		{
			name:      "short final planned page without total",
			pages:     []pageSpec{{0, limit, 100, 180}, {100, limit, 40, 0}, {140, limit, 40, 0}},
			wantCount: 180, wantTotal: 180,
		},
		{
			name:        "serial short page without total",
			pages:       []pageSpec{{0, limit, 100, 180}, {100, limit, 40, 0}, {140, limit, 40, 0}},
			concurrency: 1,
			wantCount:   180, wantTotal: 180,
		},
		{
			name:      "short final planned page after total grows",
			pages:     []pageSpec{{0, limit, 100, 250}, {100, limit, 100, 280}, {200, limit, 50, 0}, {250, limit, 30, 0}},
			wantCount: 280, wantTotal: 280,
		},
		{
			name:      "full final planned page without total",
			pages:     []pageSpec{{0, limit, 100, 200}, {100, limit, 100, 0}, {200, limit, 1, 0}},
			wantCount: 201, wantTotal: 200,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FetchAll(t.Context(), func(_ context.Context, offset, limit int) (Page[int], error) {
				for _, spec := range tt.pages {
					if offset == spec.offset && limit == spec.limit {
						items := make([]int, spec.count)
						for i := range items {
							items[i] = offset + i
						}
						return Page[int]{Items: items, TotalCount: spec.total, Meta: offset}, nil
					}
				}
				return Page[int]{}, fmt.Errorf("unexpected offset=%d, limit=%d", offset, limit)
			}, Options[int]{PageLimit: limit, Concurrency: tt.concurrency, MaxPages: len(tt.pages), KeyFunc: strconv.Itoa})
			if err != nil || len(got.Items) != tt.wantCount || got.TotalCount != tt.wantTotal ||
				got.PagesFetched != len(tt.pages) || got.LastMeta != tt.pages[len(tt.pages)-1].offset {
				t.Fatalf("FetchAll = %+v, %v; want %d items, total %d, %d pages", got, err, tt.wantCount, tt.wantTotal, len(tt.pages))
			}
			for i, item := range got.Items {
				if item != i {
					t.Fatalf("item %d = %d", i, item)
				}
			}
		})
	}
}

func TestFetchAllRecoversGapAfterDuplicatePage(t *testing.T) {
	pages := map[int]struct{ limit, start, count int }{
		0:   {100, 0, 100},
		100: {100, 100, 50},
		150: {50, 125, 25},
		175: {25, 175, 25},
		200: {100, 200, 50},
	}
	got, err := FetchAll(t.Context(), func(_ context.Context, offset, limit int) (Page[int], error) {
		spec, ok := pages[offset]
		if !ok || limit != spec.limit {
			return Page[int]{}, fmt.Errorf("unexpected offset=%d, limit=%d", offset, limit)
		}
		items := make([]int, spec.count)
		for i := range items {
			items[i] = spec.start + i
		}
		return Page[int]{Items: items, TotalCount: 250}, nil
	}, Options[int]{KeyFunc: strconv.Itoa, MaxPages: len(pages)})
	if err != nil || len(got.Items) != 225 || got.Deduplicated != 25 || got.PagesFetched != 5 || got.TotalCount != 250 {
		t.Fatalf("FetchAll returned %d items, %d duplicates, %d pages, total %d, error %v; want 225 items, 25 duplicates, 5 pages, total 250", len(got.Items), got.Deduplicated, got.PagesFetched, got.TotalCount, err)
	}
	for i, item := range got.Items {
		want := i
		if i >= 150 {
			want += 25
		}
		if item != want {
			t.Fatalf("item %d = %d, want %d", i, item, want)
		}
	}
}

func TestFetchAllGapRespectsPageLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const maxPages = 3
		var calls atomic.Int32
		_, err := FetchAll(t.Context(), func(_ context.Context, offset, limit int) (Page[int], error) {
			calls.Add(1)
			if offset == 2 {
				time.Sleep(time.Millisecond)
				limit = 1
			}
			return Page[int]{Items: make([]int, limit), TotalCount: 6}, nil
		}, Options[int]{PageLimit: 2, MaxPages: maxPages})
		if err == nil {
			t.Fatal("FetchAll succeeded with a missing item")
		}
		failure := output.ClassifyError(err).Failure
		if calls.Load() != maxPages || failure.Code != "INVALID_PAGINATION" ||
			failure.Details["PagesFetched"] != maxPages || failure.Details["ItemsFetched"] != 5 {
			t.Fatalf("calls = %d, failure = %+v", calls.Load(), failure)
		}
	})
}

func TestFetchAllPageLimitDrainsPendingPage(t *testing.T) {
	for _, tt := range []struct {
		name      string
		lastItems int
	}{
		{name: "empty page completes fetch"},
		{name: "full page still exceeds budget", lastItems: 100},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := make(chan struct{})
				got, err := FetchAll(t.Context(), func(ctx context.Context, off, _ int) (Page[int], error) {
					switch off {
					case 0:
						return Page[int]{Items: make([]int, 100), TotalCount: 250}, nil
					case 100:
						<-started
						return Page[int]{Items: make([]int, 100), TotalCount: 350}, nil
					case 200:
						close(started)
						time.Sleep(time.Millisecond)
						return Page[int]{Items: make([]int, tt.lastItems), TotalCount: 350}, ctx.Err()
					default:
						return Page[int]{}, fmt.Errorf("unexpected offset %d", off)
					}
				}, Options[int]{PageLimit: 100, MaxPages: 3, Concurrency: 4})
				if tt.lastItems == 0 {
					if err != nil || got.PagesFetched != 3 || len(got.Items) != 200 {
						t.Fatalf("FetchAll returned %d pages, %d items, error %v; want 3 pages and 200 items", got.PagesFetched, len(got.Items), err)
					}
					return
				}
				if err == nil {
					t.Fatal("FetchAll succeeded before reaching the end")
				}
				failure := output.ClassifyError(err).Failure
				if failure.Code != "INVALID_PAGINATION" || failure.Details["PagesFetched"] != 3 || failure.Details["ItemsFetched"] != 300 {
					t.Fatalf("failure = %+v, want a limit error after 3 pages and 300 items", failure)
				}
			})
		})
	}
}

func TestFetchAllBoundsConcurrencyAndMergesByOffset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var completed []int
		inFlight, peak := 0, 0
		got, err := FetchAll(t.Context(), func(_ context.Context, offset, _ int) (Page[int], error) {
			mu.Lock()
			inFlight++
			peak = max(peak, inFlight)
			mu.Unlock()

			if offset == 2 {
				time.Sleep(100 * time.Millisecond)
			} else {
				time.Sleep(10 * time.Millisecond)
			}
			mu.Lock()
			completed = append(completed, offset)
			inFlight--
			mu.Unlock()
			return Page[int]{Items: []int{offset, offset + 1}, TotalCount: 10, Meta: offset}, nil
		}, Options[int]{PageLimit: 2, Concurrency: 2})
		if err != nil {
			t.Fatal(err)
		}
		if peak != 2 || !slices.Equal(completed, []int{0, 4, 6, 8, 2}) {
			t.Fatalf("peak concurrency = %d, completion order = %v", peak, completed)
		}
		if !slices.Equal(got.Items, []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}) ||
			got.TotalCount != 10 || got.PagesFetched != 5 || got.FirstMeta != 0 || got.LastMeta != 8 {
			t.Fatalf("unexpected result: %+v", got)
		}
	})
}

func TestFetchAllDeduplicatesOnlyAcrossPages(t *testing.T) {
	pages := [][]string{{"a", "a", "", "b"}, {"a", "c", "c", ""}, {"c", "b", ""}}
	got, err := FetchAll(t.Context(), func(_ context.Context, offset, limit int) (Page[string], error) {
		return Page[string]{Items: pages[offset/limit], TotalCount: 11}, nil
	}, Options[string]{PageLimit: 4, KeyFunc: func(s string) string { return s }})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a", "a", "", "b", "c", "c", "", ""}
	if !slices.Equal(got.Items, want) || got.Deduplicated != 3 || got.TotalCount != 11 || got.PagesFetched != 3 {
		t.Fatalf("result = %+v, want items %v and three deduplicated", got, want)
	}
}

func TestFetchAllRetriesRateLimitsWithCappedExponentialBackoff(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
	}{
		{name: "CLI kind", err: output.NewCLIError(&output.Failure{Kind: output.KindRateLimit, Message: "limited"})},
		{name: "SDK suffix", err: sdkerrors.NewTencentCloudSDKError("RequestLimitExceeded.UinLimitExceeded", "limited", "req-1")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts []time.Time
				got, err := FetchAll(t.Context(), func(_ context.Context, offset, _ int) (Page[int], error) {
					if offset == 1 {
						attempts = append(attempts, time.Now())
						if len(attempts) <= 3 {
							return Page[int]{}, fmt.Errorf("fetch: %w", tt.err)
						}
					}
					return Page[int]{Items: []int{offset}, TotalCount: 2}, nil
				}, Options[int]{PageLimit: 1, RetryMaxDelay: 600 * time.Millisecond, JitterFraction: -1})
				if err != nil || !slices.Equal(got.Items, []int{0, 1}) || len(attempts) != 4 {
					t.Fatalf("result = %+v, err = %v, attempts = %d", got, err, len(attempts))
				}
				want := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, 600 * time.Millisecond}
				for i, delay := range want {
					if got := attempts[i+1].Sub(attempts[i]); got != delay {
						t.Errorf("retry %d delay = %s, want %s", i+1, got, delay)
					}
				}
			})
		})
	}
}

func TestFetchAllDoesNotRetryCapacityErrors(t *testing.T) {
	for _, code := range []string{"LimitExceeded.CPU", "ResourceInsufficient.SubnetIP"} {
		cause := client.ClassifyError(sdkerrors.NewTencentCloudSDKError(code, "capacity exhausted", "req-1"))
		calls := 0
		_, err := FetchAll(t.Context(), func(context.Context, int, int) (Page[int], error) {
			calls++
			return Page[int]{}, cause
		}, Options[int]{RetryBaseDelay: time.Millisecond})
		if !errors.Is(err, cause) || calls != 1 {
			t.Errorf("%s: got %v after %d calls, want the original failure after one call", code, err, calls)
		}
	}
}

func TestFetchAllExhaustedRetriesPreserveFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := output.NewCLIError(&output.Failure{
			Code: "RequestLimitExceeded.UinLimitExceeded", Kind: output.KindRateLimit,
			Message: "quota reached", Hint: "Wait until the quota resets.", Retryable: true,
			Details: map[string]any{"RequestId": "req-42", "Quota": 12},
		})
		attempts := 0
		result, err := FetchAll(t.Context(), func(_ context.Context, offset, _ int) (Page[int], error) {
			if offset == 0 {
				return Page[int]{Items: []int{1}, TotalCount: 2}, nil
			}
			attempts++
			return Page[int]{}, fmt.Errorf("fetch: %w", root)
		}, Options[int]{PageLimit: 1, MaxRetries: 2, FilterHint: "Filter by --tool-id."})
		if !errors.Is(err, root) || attempts != 3 || result.PagesFetched != 0 {
			t.Fatalf("result = %+v, err = %v, attempts = %d", result, err, attempts)
		}
		want := map[string]any{
			"PagesFetched": 1, "ItemsFetched": 1, "FailedOffset": 1, "TotalPages": 2,
			"FilterHint": "Filter by --tool-id.", "RequestId": "req-42", "Quota": 12,
		}
		checkPaginationFailure(t, err, root, want)
		if !maps.Equal(root.Failure.Details, map[string]any{"RequestId": "req-42", "Quota": 12}) {
			t.Fatalf("source details were modified: %+v", root.Failure.Details)
		}
	})
}

func TestFetchAllProbeFailureIsReturnedDirectly(t *testing.T) {
	root := output.NewCLIError(&output.Failure{Code: "RequestLimitExceeded", Kind: output.KindRateLimit, Message: "limited"})
	calls := 0
	got, err := FetchAll(t.Context(), func(_ context.Context, offset, limit int) (Page[int], error) {
		calls++
		if offset != 0 || limit != DefaultPageLimit {
			t.Errorf("offset = %d, limit = %d", offset, limit)
		}
		return Page[int]{}, root
	}, Options[int]{MaxRetries: -1, FilterHint: "Filter the query."})
	if err != root || calls != 1 || got.PagesFetched != 0 {
		t.Fatalf("result = %+v, err = %v, calls = %d", got, err, calls)
	}
}

func TestFetchAllCancelsSiblingsAndReturnsFirstError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := output.NewCLIError(&output.Failure{
			Code: "UnauthorizedOperation", Kind: output.KindAuthOrPermission, Message: "permission denied", Hint: "Check permissions for this project.",
		})
		root.Failure.Details = map[string]any{"RequestId": "req-denied"}
		siblingStarted := make(chan struct{})
		var siblingCanceled atomic.Bool
		var calls atomic.Int32
		got, err := FetchAll(t.Context(), func(ctx context.Context, offset, _ int) (Page[int], error) {
			calls.Add(1)
			switch offset {
			case 0:
				return Page[int]{Items: []int{0}, TotalCount: 5}, nil
			case 1:
				<-siblingStarted
				return Page[int]{}, fmt.Errorf("fetch: %w", root)
			case 2:
				close(siblingStarted)
				<-ctx.Done()
				siblingCanceled.Store(true)
				return Page[int]{}, fmt.Errorf("sibling: %w", ctx.Err())
			default:
				return Page[int]{}, fmt.Errorf("unexpected fetch at offset %d", offset)
			}
		}, Options[int]{PageLimit: 1, Concurrency: 2, FilterHint: "Filter by --instance-ids."})
		if !siblingCanceled.Load() || calls.Load() != 3 || got.PagesFetched != 0 ||
			!errors.Is(err, root) || errors.Is(err, context.Canceled) {
			t.Fatalf("result = %+v, err = %v, calls = %d, sibling canceled = %t", got, err, calls.Load(), siblingCanceled.Load())
		}
		checkPaginationFailure(t, err, root, map[string]any{
			"PagesFetched": 1, "ItemsFetched": 1, "FailedOffset": 1, "TotalPages": 5,
			"FilterHint": "Filter by --instance-ids.", "RequestId": "req-denied",
		})
	})
}

func checkPaginationFailure(t *testing.T, err error, root *output.CLIError, details map[string]any) {
	t.Helper()
	var as *output.CLIError
	if !errors.As(err, &as) || as == root || !maps.Equal(as.Failure.Details, details) {
		t.Fatalf("errors.As did not find annotated failure: %+v", as)
	}
	classified := output.ClassifyError(err)
	if classified.ExitCode != root.ExitCode || classified.Failure.Code != root.Failure.Code ||
		classified.Failure.Kind != root.Failure.Kind || classified.Failure.Message != root.Failure.Message ||
		classified.Failure.Hint != root.Failure.Hint || classified.Failure.Retryable != root.Failure.Retryable ||
		!maps.Equal(classified.Failure.Details, details) {
		t.Fatalf("classified failure = %+v, exit code = %d", classified.Failure, classified.ExitCode)
	}
}

func TestFetchAllSerialErrorAddsFilterHint(t *testing.T) {
	root := output.NewCLIError(&output.Failure{Code: "Unavailable", Kind: output.KindGenericError, Message: "try later"})
	_, err := FetchAll(t.Context(), func(_ context.Context, offset, _ int) (Page[int], error) {
		if offset == 0 {
			return Page[int]{Items: []int{0}}, nil
		}
		return Page[int]{}, root
	}, Options[int]{PageLimit: 1, FilterHint: "Filter by --filters."})
	if !errors.Is(err, root) {
		t.Fatalf("error = %v, want original cause", err)
	}
	classified := output.ClassifyError(err)
	want := map[string]any{"PagesFetched": 1, "ItemsFetched": 1, "FailedOffset": 1, "FilterHint": "Filter by --filters."}
	if classified.Failure.Hint != "Filter by --filters." || !maps.Equal(classified.Failure.Details, want) || root.Failure.Hint != "" {
		t.Fatalf("classified failure = %+v, source hint = %q", classified.Failure, root.Failure.Hint)
	}
}

func TestFetchAllPreservesRawSDKErrorDetails(t *testing.T) {
	root := sdkerrors.NewTencentCloudSDKError("RequestLimitExceeded.UinLimitExceeded", "quota reached", "req-42")
	_, err := FetchAll(t.Context(), func(_ context.Context, offset, _ int) (Page[int], error) {
		if offset == 0 {
			return Page[int]{Items: []int{0}}, nil
		}
		return Page[int]{}, fmt.Errorf("fetch: %w", root)
	}, Options[int]{PageLimit: 1, MaxRetries: -1})
	var sdkErr *sdkerrors.TencentCloudSDKError
	if !errors.As(err, &sdkErr) || sdkErr != root {
		t.Fatalf("error = %v, want the original SDK error in the cause chain", err)
	}
	classified := output.ClassifyError(err)
	if classified.Failure.Code != sdkErr.GetCode() || classified.Failure.Message != sdkErr.GetMessage() ||
		classified.Failure.Details["RequestId"] != sdkErr.GetRequestId() {
		t.Fatalf("classified failure = %+v", classified.Failure)
	}
}

func TestFetchAllParentCancellation(t *testing.T) {
	for _, tt := range []struct {
		name        string
		concurrency int
		retry       bool
	}{
		{name: "serial", concurrency: 1},
		{name: "concurrent", concurrency: 2},
		{name: "during retry backoff", concurrency: 1, retry: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				got, err := FetchAll(ctx, func(ctx context.Context, offset, _ int) (Page[int], error) {
					if offset == 0 {
						return Page[int]{Items: []int{0}, TotalCount: 4}, nil
					}
					if tt.retry {
						return Page[int]{}, sdkerrors.NewTencentCloudSDKError("RequestLimitExceeded", "limited", "req-1")
					}
					<-ctx.Done()
					return Page[int]{}, fmt.Errorf("fetch: %w", ctx.Err())
				}, Options[int]{PageLimit: 1, Concurrency: tt.concurrency, RetryBaseDelay: time.Hour, RetryMaxDelay: time.Hour})
				if err != ctx.Err() || !errors.Is(err, context.DeadlineExceeded) || got.PagesFetched != 0 {
					t.Fatalf("result = %+v, err = %v, context error = %v", got, err, ctx.Err())
				}
			})
		})
	}
}

func TestFetchAllSerialWhenTotalIsUnknown(t *testing.T) {
	for _, tt := range []struct {
		name  string
		last  []int
		total int64
	}{
		{name: "short page", last: []int{4}},
		{name: "empty page"},
		{name: "oversized page", last: []int{4, 5, 6}},
		{name: "later total", last: []int{4, 5}, total: 6},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var offsets []int
			got, err := FetchAll(t.Context(), func(_ context.Context, offset, limit int) (Page[int], error) {
				offsets = append(offsets, offset)
				if offset == 4 {
					return Page[int]{Items: tt.last, Meta: offset, TotalCount: tt.total}, nil
				}
				if offset > 4 {
					return Page[int]{}, fmt.Errorf("unexpected offset %d", offset)
				}
				return Page[int]{Items: []int{offset, offset + 1}, Meta: offset}, nil
			}, Options[int]{PageLimit: 2, MaxPages: 3})
			want := append([]int{0, 1, 2, 3}, tt.last...)
			if err != nil || !slices.Equal(offsets, []int{0, 2, 4}) || !slices.Equal(got.Items, want) ||
				got.TotalCount != tt.total || got.PagesFetched != 3 || got.FirstMeta != 0 || got.LastMeta != 4 {
				t.Fatalf("offsets = %v, result = %+v, err = %v", offsets, got, err)
			}
		})
	}
}

func TestFetchAllDuplicateOnlyPagesRespectPageLimit(t *testing.T) {
	for _, total := range []int64{0, 10} {
		t.Run(fmt.Sprintf("total=%d", total), func(t *testing.T) {
			var offsets []int
			_, err := FetchAll(t.Context(), func(_ context.Context, offset, _ int) (Page[string], error) {
				offsets = append(offsets, offset)
				page := Page[string]{Items: []string{"a", "b"}}
				if offset > 0 {
					page.TotalCount = total
				}
				return page, nil
			}, Options[string]{PageLimit: 2, MaxPages: 4, Concurrency: 1, KeyFunc: func(s string) string { return s }})
			if err == nil || output.ClassifyError(err).Failure.Code != "INVALID_PAGINATION" ||
				!slices.Equal(offsets, []int{0, 2, 4, 6}) {
				t.Fatalf("offsets = %v, err = %v, want four fetches before the page limit", offsets, err)
			}
		})
	}
}

func TestFetchAllEmptyKeysDoNotStopSerialPagination(t *testing.T) {
	got, err := FetchAll(t.Context(), func(_ context.Context, offset, _ int) (Page[string], error) {
		if offset == 2 {
			return Page[string]{}, nil
		}
		return Page[string]{Items: []string{""}}, nil
	}, Options[string]{PageLimit: 1, MaxPages: 3, KeyFunc: func(s string) string { return s }})
	if err != nil || !slices.Equal(got.Items, []string{"", ""}) || got.PagesFetched != 3 || got.Deduplicated != 0 {
		t.Fatalf("result = %+v, err = %v", got, err)
	}
}

func TestFetchAllConcurrentTailGrowth(t *testing.T) {
	for _, tt := range []struct {
		name        string
		total       int64
		wantOffsets []int
	}{
		{name: "exact multiple", total: 4, wantOffsets: []int{0, 2}},
		{name: "growing tail", total: 7, wantOffsets: []int{0, 2, 4, 6}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var offsets []int
			got, err := FetchAll(t.Context(), func(_ context.Context, offset, _ int) (Page[int], error) {
				mu.Lock()
				offsets = append(offsets, offset)
				mu.Unlock()
				if offset == 0 {
					return Page[int]{Items: []int{0, 1}, TotalCount: 4}, nil
				}
				items := make([]int, 0, 2)
				for i := offset; i < min(offset+2, int(tt.total)); i++ {
					items = append(items, i)
				}
				return Page[int]{Items: items, TotalCount: tt.total, Meta: offset}, nil
			}, Options[int]{PageLimit: 2, MaxPages: len(tt.wantOffsets)})
			slices.Sort(offsets)
			if err != nil || !slices.Equal(offsets, tt.wantOffsets) || len(got.Items) != int(tt.total) ||
				got.TotalCount != tt.total || got.PagesFetched != len(offsets) || got.LastMeta != tt.wantOffsets[len(tt.wantOffsets)-1] {
				t.Fatalf("offsets = %v, result = %+v, err = %v", offsets, got, err)
			}
		})
	}
}

func TestFetchAllUsesLastPageTotalWhenKnown(t *testing.T) {
	for _, tt := range []struct {
		name      string
		lastTotal int64
		wantTotal int64
	}{
		{name: "shrinking total", lastTotal: 200, wantTotal: 200},
		{name: "missing total", wantTotal: 200},
		{name: "negative total", lastTotal: -1, wantTotal: 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const limit = 100
			pages := []Page[int]{
				{Items: make([]int, limit), TotalCount: 300},
				{Items: make([]int, limit), TotalCount: 200},
				{TotalCount: tt.lastTotal},
			}
			got, err := FetchAll(t.Context(), func(_ context.Context, offset, pageLimit int) (Page[int], error) {
				return pages[offset/pageLimit], nil
			}, Options[int]{PageLimit: limit})
			if err != nil || got.TotalCount != tt.wantTotal || got.PagesFetched != 3 || len(got.Items) != 200 {
				t.Fatalf("TotalCount = %d, PagesFetched = %d, items = %d, err = %v; want total %d, 3 pages, 200 items", got.TotalCount, got.PagesFetched, len(got.Items), err, tt.wantTotal)
			}
		})
	}
}

func TestFetchAllReportsPageLimit(t *testing.T) {
	const filterHint = "Filter by --tool-id."
	for _, tt := range []struct {
		name      string
		maxPages  int
		total     int64
		wantPages int64
		calls     int32
		hint      string
	}{
		{name: "one item over capacity", maxPages: DefaultMaxPages, total: DefaultMaxPages*DefaultPageLimit + 1, wantPages: DefaultMaxPages + 1, calls: 1, hint: filterHint},
		{name: "largest total", maxPages: DefaultMaxPages, total: math.MaxInt64, wantPages: math.MaxInt64/DefaultPageLimit + 1, calls: 1, hint: filterHint},
		{name: "unknown total", maxPages: 3, calls: 3, hint: filterHint},
		{name: "default hint", maxPages: 3, calls: 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			items := make([]int, DefaultPageLimit)
			got, err := FetchAll(t.Context(), func(_ context.Context, _, _ int) (Page[int], error) {
				calls.Add(1)
				return Page[int]{Items: items, TotalCount: tt.total}, nil
			}, Options[int]{MaxPages: tt.maxPages, FilterHint: tt.hint})
			limitErr, ok := err.(*output.CLIError)
			if !ok || calls.Load() != tt.calls || got.PagesFetched != 0 {
				t.Fatalf("calls = %d, result = %+v, err = %T %v; want %d calls and a *output.CLIError", calls.Load(), got, err, err, tt.calls)
			}
			wantDetails := map[string]any{
				"MaxPages":     tt.maxPages,
				"PagesFetched": int(tt.calls),
				"ItemsFetched": int(tt.calls) * DefaultPageLimit,
			}
			if tt.total > 0 {
				wantDetails["TotalCount"] = tt.total
				wantDetails["TotalPages"] = tt.wantPages
			}
			wantHint := "Narrow the query with filter flags, or paginate with --offset and --limit."
			if tt.hint != "" {
				wantHint = tt.hint
				wantDetails["FilterHint"] = tt.hint
			}
			failure := limitErr.Failure
			if failure.Code != "INVALID_PAGINATION" || failure.Kind != output.KindUsage || failure.Retryable || limitErr.ExitCode != output.ExitUsage {
				t.Errorf("failure = %+v, exit code = %d", failure, limitErr.ExitCode)
			}
			if !strings.Contains(failure.Message, fmt.Sprintf("limit of %d pages", tt.maxPages)) {
				t.Errorf("message = %q, want a limit of %d pages", failure.Message, tt.maxPages)
			}
			if failure.Hint != wantHint || !maps.Equal(failure.Details, wantDetails) {
				t.Errorf("hint = %q, details = %#v; want %q and %#v", failure.Hint, failure.Details, wantHint, wantDetails)
			}
		})
	}
}

func TestFetchAllProgress(t *testing.T) {
	t.Run("fast page leaves stderr untouched", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var buf bytes.Buffer
			sp := progress.New(&buf)
			_, err := FetchAll(t.Context(), func(_ context.Context, _, _ int) (Page[int], error) {
				time.Sleep(100 * time.Millisecond)
				return Page[int]{Items: []int{0}}, nil
			}, Options[int]{Spinner: sp})
			time.Sleep(DefaultProgressDelay)
			if err != nil || buf.Len() != 0 {
				t.Fatalf("stderr = %q, err = %v", buf.String(), err)
			}
		})
	})
	t.Run("concurrent progress stays monotonic and clears", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var buf bytes.Buffer
			sp := progress.New(&buf)
			delays := []time.Duration{0, 850 * time.Millisecond, 530 * time.Millisecond, 690 * time.Millisecond}
			_, err := FetchAll(t.Context(), func(_ context.Context, offset, limit int) (Page[int], error) {
				time.Sleep(delays[offset/limit])
				return Page[int]{Items: []int{offset, offset + 1}, TotalCount: 8}, nil
			}, Options[int]{PageLimit: 2, Spinner: sp, ResourceLabel: "records"})
			if err != nil {
				t.Fatal(err)
			}
			stderr := buf.String()
			time.Sleep(time.Second)
			synctest.Wait()
			if buf.String() != stderr || !strings.HasSuffix(stderr, "\r\033[K") || strings.Contains(stderr, "\n") {
				t.Fatalf("spinner output was not cleared: %q", stderr)
			}
			pattern := regexp.MustCompile(`Fetching records: (\d+)/8 \((\d+)/4 pages\)\.\.\.`)
			var visible []int
			for _, match := range pattern.FindAllStringSubmatch(stderr, -1) {
				items, _ := strconv.Atoi(match[1])
				pages, _ := strconv.Atoi(match[2])
				if items != 2*pages {
					t.Fatalf("inconsistent progress counts: %q", match[0])
				}
				visible = append(visible, pages)
			}
			if !slices.IsSorted(visible) || !slices.Equal(slices.Compact(visible), []int{1, 2, 3}) {
				t.Fatalf("progress did not show monotonic page counts: %q", stderr)
			}
		})
	})
	t.Run("gap recovery refreshes progress before the next request finishes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var stderr bytes.Buffer
			var duringGap string
			got, err := FetchAll(t.Context(), func(_ context.Context, offset, limit int) (Page[int], error) {
				count, total := limit, int64(250)
				switch offset {
				case 100, 200:
					count = 50
				case 150:
					count = 30
					total = 0
				case 180:
					time.Sleep(DefaultProgressDelay + 80*time.Millisecond)
					synctest.Wait()
					duringGap = stderr.String()
				}
				items := make([]int, count)
				for i := range items {
					items[i] = offset + i
				}
				return Page[int]{Items: items, TotalCount: total}, nil
			}, Options[int]{Spinner: progress.New(&stderr), ResourceLabel: "records", MaxPages: 5})
			if err != nil || len(got.Items) != 250 || got.PagesFetched != 5 {
				t.Fatalf("FetchAll returned %d items, %d pages, error %v; want 250 items and 5 pages", len(got.Items), got.PagesFetched, err)
			}
			if !strings.Contains(duringGap, "Fetching records: 230/250 (4/4 pages)...") {
				t.Fatalf("progress during gap request = %q, want 230/250 (4/4 pages)", duringGap)
			}
			if !strings.HasSuffix(stderr.String(), "\r\033[K") {
				t.Fatalf("spinner did not clear stderr: %q", stderr.String())
			}
		})
	})
}

func TestFetchAllIntervalCoverageRegressions(t *testing.T) {
	type pageSpec struct {
		limit, start, count int
		total               int64
		delay               time.Duration
	}
	for _, tc := range []struct {
		name        string
		concurrency int
		pages       map[int]pageSpec
		wantItems   []int
		wantTotal   int64
		lastOffset  int
	}{
		{
			name: "short probe followed by duplicate-only page",
			pages: map[int]pageSpec{
				0:   {100, 0, 50, 120, 0},
				50:  {100, 0, 25, 120, 0},
				75:  {100, 50, 25, 120, 0},
				100: {100, 75, 20, 120, 0},
			},
			wantItems: itemRange(0, 95), wantTotal: 120, lastOffset: 100,
		},
		{
			name: "gap expands the known tail despite a later lower total",
			pages: map[int]pageSpec{
				0:   {100, 0, 100, 250, 0},
				100: {100, 100, 50, 250, 0},
				150: {50, 150, 50, 280, 0},
				200: {100, 200, 50, 250, time.Millisecond},
				250: {100, 250, 30, 0, 0},
			},
			wantItems: itemRange(0, 280), wantTotal: 250, lastOffset: 250,
		},
		{
			name:        "serial duplicate-only page still covers its interval",
			concurrency: 1,
			pages: map[int]pageSpec{
				0:   {100, 0, 100, 500, 0},
				100: {100, 0, 100, 500, 0},
				200: {100, 200, 100, 500, 0},
				300: {100, 300, 100, 500, 0},
				400: {100, 400, 100, 500, 0},
			},
			wantItems: append(itemRange(0, 100), itemRange(200, 300)...), wantTotal: 500, lastOffset: 400,
		},
		{
			name: "empty frontier retains later fetched segments",
			pages: map[int]pageSpec{
				0:   {100, 0, 100, 300, 0},
				100: {100, 0, 0, 0, 0},
				200: {100, 200, 50, 250, time.Millisecond},
			},
			wantItems: append(itemRange(0, 100), itemRange(200, 50)...), wantTotal: 250, lastOffset: 200,
		},
		{
			name: "early empty tail waits for a pending prefix",
			pages: map[int]pageSpec{
				0:   {100, 0, 100, 300, 0},
				100: {100, 100, 100, 200, time.Millisecond},
				200: {100, 0, 0, 0, 0},
			},
			wantItems: itemRange(0, 200), wantTotal: 200, lastOffset: 200,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				got, err := FetchAll(t.Context(), func(_ context.Context, off, lim int) (Page[int], error) {
					p, ok := tc.pages[off]
					if !ok || p.limit != lim {
						return Page[int]{}, fmt.Errorf("unexpected request at offset %d with limit %d", off, lim)
					}
					time.Sleep(p.delay)
					return Page[int]{Items: itemRange(p.start, p.count), TotalCount: p.total, Meta: off}, nil
				}, Options[int]{Concurrency: tc.concurrency, KeyFunc: strconv.Itoa, MaxPages: len(tc.pages) + 1})
				if err != nil || !slices.Equal(got.Items, tc.wantItems) || got.TotalCount != tc.wantTotal ||
					got.PagesFetched != len(tc.pages) || got.FirstMeta != 0 || got.LastMeta != tc.lastOffset {
					t.Fatalf("FetchAll returned %d items, total %d, %d pages, metadata %v..%v, error %v; want %d items, total %d and %d pages",
						len(got.Items), got.TotalCount, got.PagesFetched, got.FirstMeta, got.LastMeta, err, len(tc.wantItems), tc.wantTotal, len(tc.pages))
				}
			})
		})
	}
}

func TestFetchAllStaticServerProperty(t *testing.T) {
	for seed := range 250 {
		rng := rand.New(rand.NewPCG(uint64(seed), 1))
		n, limit := rng.IntN(651), 5+rng.IntN(46)
		capacity := 1 + rng.IntN(2*limit)
		capFirstPage := rng.IntN(2) == 0
		for _, concurrency := range []int{1, 4} {
			got, err := FetchAll(t.Context(), func(_ context.Context, off, lim int) (Page[int], error) {
				count := min(lim, max(0, n-off))
				if capFirstPage || off > 0 {
					count = min(count, capacity)
				}
				total := int64(n)
				pageRNG := rand.New(rand.NewPCG(uint64(seed), uint64(off)))
				// A nonfinal short page needs a known total to distinguish it
				// from EOF. For capped servers, advertise it on the probe.
				if pageRNG.IntN(3) == 0 && (off > 0 || capacity >= limit || n <= capacity) {
					total = 0
				}
				return Page[int]{Items: itemRange(off, count), TotalCount: total}, nil
			}, Options[int]{PageLimit: limit, Concurrency: concurrency})
			if err != nil || !slices.Equal(got.Items, itemRange(0, n)) {
				t.Fatalf("seed %d, concurrency %d, limit %d, cap %d: got %d items, want %d consecutive items, err = %v",
					seed, concurrency, limit, capacity, len(got.Items), n, err)
			}
		}
	}
}

func TestFetchAllAdversarialServerProperty(t *testing.T) {
	const maxPages = 24
	for seed := range 320 {
		synctest.Test(t, func(t *testing.T) {
			type observation struct {
				off, lim, count int
				total           int64
			}
			var mu sync.Mutex
			var observed []observation
			var active atomic.Int32
			rng := rand.New(rand.NewPCG(uint64(seed), 2))
			limit, size := 5+rng.IntN(46), 20+rng.IntN(400)
			concurrency := 1 + rng.IntN(4)
			got, err := FetchAll(t.Context(), func(_ context.Context, off, lim int) (Page[int], error) {
				active.Add(1)
				defer active.Add(-1)
				rng := rand.New(rand.NewPCG(uint64(seed), uint64(off)*64+uint64(lim)))
				total := max(0, size+rng.IntN(101)-50)
				count := min(lim, max(0, total-off))
				if off > 0 && rng.IntN(3) == 0 {
					count = rng.IntN(count + 1)
				}
				if rng.IntN(3) == 0 {
					total = 0
				}
				start := off
				if rng.IntN(3) == 0 {
					start = max(0, off-lim)
				}
				time.Sleep(time.Duration(rng.IntN(10)) * time.Millisecond)
				mu.Lock()
				observed = append(observed, observation{off, lim, count, int64(total)})
				mu.Unlock()
				return Page[int]{Items: itemRange(start, count), TotalCount: int64(total), Meta: off}, nil
			}, Options[int]{PageLimit: limit, Concurrency: concurrency, MaxPages: maxPages, KeyFunc: strconv.Itoa})
			if active.Load() != 0 || len(observed) > maxPages || len(observed) == 0 {
				t.Fatalf("seed %d: %d active workers, %d responses", seed, active.Load(), len(observed))
			}
			if err != nil {
				if failure := output.ClassifyError(err).Failure; failure.Code != "INVALID_PAGINATION" {
					t.Fatalf("seed %d: unexpected failure %+v", seed, failure)
				}
				return
			}
			covered, endsAt, emptyAt := map[int]bool{}, map[int]bool{}, map[int]bool{}
			var maxTotal int64
			lastOff := 0
			for _, obs := range observed {
				lastOff = max(lastOff, obs.off)
				maxTotal = max(maxTotal, obs.total)
				if obs.count == 0 {
					emptyAt[obs.off] = true
				} else if obs.count < obs.lim || obs.total > 0 {
					endsAt[obs.off+obs.count] = true
				}
				for pos := range obs.count {
					covered[obs.off+pos] = true
				}
			}
			f := 0
			for covered[f] {
				f++
			}
			if !emptyAt[f] && (int64(f) < maxTotal || !endsAt[f]) {
				t.Fatalf("seed %d: stopped at frontier %d with maxTotal %d, observations = %+v", seed, f, maxTotal, observed)
			}
			if got.PagesFetched != len(observed) || got.FirstMeta != 0 || got.LastMeta != lastOff {
				t.Fatalf("seed %d: %d pages, metadata = %v..%v, observations = %+v",
					seed, got.PagesFetched, got.FirstMeta, got.LastMeta, observed)
			}
		})
	}
}

func TestFetchAllStopsProbingBeyondKnownEmptyOnShrinkingList(t *testing.T) {
	t.Parallel()

	// Coordinator unit check: clamp limit to minEmpty-c and do not dispatch at/past minEmpty.
	c := &coordinator[int]{
		segs: []segment[int]{
			{off: 0, lim: 100, Page: Page[int]{Items: itemRange(0, 100), TotalCount: 600}},
			{off: 100, lim: 100, Page: Page[int]{Items: itemRange(100, 50), TotalCount: 150}},
		},
		pending:  map[int]int{300: 100, 400: 100},
		endsAt:   map[int]bool{100: true, 150: true},
		emptyAt:  map[int]any{200: 200},
		maxTotal: 600,
	}
	off, lim, ok := c.next(100)
	if !ok || off != 150 || lim != 50 {
		t.Fatalf("first next(100) = (%d, %d, %t), want (150, 50, true)", off, lim, ok)
	}
	c.pending[off] = lim
	if off2, lim2, ok2 := c.next(100); ok2 {
		t.Fatalf("second next(100) = (%d, %d, true), want no dispatch past empty offset 200", off2, lim2)
	}

	// End-to-end FetchAll check: page 0 reports TotalCount=600, concurrency 4 dispatches
	// 100/200/300/400; offset 200 returns empty first, offset 100 returns 50 items.
	// FetchAll must clamp the gap probe to (150, 50) and never probe offsets > 400 or 250/350.
	synctest.Test(t, func(t *testing.T) {
		type call struct{ off, lim int }
		var (
			mu             sync.Mutex
			calls          []call
			got            Result[int]
			fetchErr       error
			done           = make(chan struct{})
			release100     = make(chan struct{})
			release150     = make(chan struct{})
			release300_400 = make(chan struct{})
		)
		go func() {
			defer close(done)
			got, fetchErr = FetchAll(t.Context(), func(_ context.Context, off, lim int) (Page[int], error) {
				mu.Lock()
				calls = append(calls, call{off: off, lim: lim})
				mu.Unlock()

				switch off {
				case 0:
					return Page[int]{Items: itemRange(0, 100), TotalCount: 600, Meta: 0}, nil
				case 200:
					return Page[int]{TotalCount: 150, Meta: 200}, nil
				case 100:
					<-release100
					return Page[int]{Items: itemRange(100, 50), TotalCount: 150, Meta: 100}, nil
				case 150:
					<-release150
					return Page[int]{TotalCount: 150, Meta: 150}, nil
				case 300, 400:
					<-release300_400
					return Page[int]{TotalCount: 150, Meta: off}, nil
				default:
					t.Errorf("unexpected probe beyond known empty offset 200: off=%d lim=%d", off, lim)
					return Page[int]{TotalCount: 150, Meta: off}, nil
				}
			}, Options[int]{PageLimit: 100, Concurrency: 4, MaxPages: 10})
		}()

		// Wait until page 0, empty 200, and dispatches 100/300/400 have all settled in the coordinator.
		synctest.Wait()
		close(release100)
		// Wait until 100 is folded and the coordinator finishes dispatching any follow-up work.
		// With the fix, only (150, 50) is dispatched; without it, 250/350 would also be dispatched here.
		synctest.Wait()
		close(release150)
		close(release300_400)
		<-done

		if fetchErr != nil {
			t.Fatalf("FetchAll() error = %v", fetchErr)
		}
		if len(got.Items) != 150 || got.TotalCount != 150 {
			t.Fatalf("FetchAll() = %d items (total=%d), want 150 (total=150)", len(got.Items), got.TotalCount)
		}
		mu.Lock()
		defer mu.Unlock()
		sawClamped150 := false
		for _, req := range calls {
			if req.off == 150 {
				if req.lim != 50 {
					t.Fatalf("gap probe at offset 150 had lim=%d, want 50", req.lim)
				}
				sawClamped150 = true
			}
			if req.off == 250 || req.off == 350 || req.off >= 450 {
				t.Fatalf("unexpected probe past empty offset 200: %+v (all calls: %+v)", req, calls)
			}
		}
		if !sawClamped150 {
			t.Fatalf("expected clamped probe (150, 50), got calls %+v", calls)
		}
	})
}

func itemRange(start, count int) []int {
	items := make([]int, count)
	for i := range items {
		items[i] = start + i
	}
	return items
}

func TestFetchAllCountsSingleItemPages(t *testing.T) {
	result, err := FetchAll(t.Context(), func(_ context.Context, offset, limit int) (Page[int], error) {
		return Page[int]{Items: []int{offset}, TotalCount: 4}, nil
	}, Options[int]{PageLimit: 1})
	if err != nil || result.PagesFetched != 4 {
		t.Fatalf("pages=%+v err=%v", result, err)
	}
}
