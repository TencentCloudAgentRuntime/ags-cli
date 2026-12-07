// Package pagination fetches offset-based API pages with bounded concurrency.
package pagination

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
)

const (
	DefaultPageLimit      = 100
	DefaultConcurrency    = 4
	DefaultMaxPages       = 1000
	DefaultMaxRetries     = 3
	DefaultRetryBaseDelay = 250 * time.Millisecond
	DefaultRetryMaxDelay  = 4 * time.Second
	DefaultJitterFraction = 0.2
	DefaultProgressDelay  = 400 * time.Millisecond
)

// Page is the response to one offset and limit, including optional metadata.
// A nonpositive TotalCount means the server did not provide a count.
type Page[T any] struct {
	Items      []T
	TotalCount int64
	Meta       any
}

// FetchPageFunc fetches a page. It may be called concurrently after page zero.
type FetchPageFunc[T any] func(ctx context.Context, offset, limit int) (Page[T], error)

// Options controls pagination, retry behavior, and progress reporting.
// Zero values use the defaults. Negative MaxRetries and JitterFraction disable
// retries and jitter respectively. A negative ProgressDelay removes the delay.
type Options[T any] struct {
	PageLimit      int
	Concurrency    int
	MaxPages       int
	MaxRetries     int
	RetryBaseDelay time.Duration
	RetryMaxDelay  time.Duration
	JitterFraction float64
	// SinglePageOnly stops after the initial response for non-paginated queries.
	SinglePageOnly bool
	// KeyFunc optionally identifies items across pages. Empty keys are kept.
	KeyFunc       func(T) string
	Spinner       *progress.Spinner
	ProgressDelay time.Duration
	ResourceLabel string
	FilterHint    string
}

// Result contains the ordered items and metadata from a complete fetch.
type Result[T any] struct {
	Items        []T
	TotalCount   int64
	PagesFetched int
	Deduplicated int
	FirstMeta    any
	LastMeta     any
}

// FetchAll fetches and merges pages in offset order. A failed page fetch after
// the initial probe includes progress details.
func FetchAll[T any](ctx context.Context, fetch FetchPageFunc[T], opts Options[T]) (Result[T], error) {
	opts = opts.withDefaults()
	sp := opts.Spinner
	defer sp.Cleanup()
	sp.StartAfter(opts.ProgressDelay, fmt.Sprintf("Fetching %s...", opts.ResourceLabel))

	// Probe serially to determine the page plan and ensure lazy control-plane
	// client initialization completes before concurrent workers start.
	first, err := fetchWithRetry(ctx, 0, opts.PageLimit, fetch, opts)
	if err != nil {
		return Result[T]{}, err
	}
	pages := []Page[T]{first}
	if opts.SinglePageOnly || pageComplete(first, 0, opts.PageLimit, 0) {
		return mergePages(pages, opts.KeyFunc), nil
	}
	var totalPages int
	if first.TotalCount > int64(len(first.Items)) {
		totalPages64 := pagesForTotal(first.TotalCount, opts.PageLimit)
		if totalPages64 > int64(opts.MaxPages) {
			return Result[T]{}, paginationLimitError(opts, 1, len(first.Items), first.TotalCount)
		}
		totalPages = int(totalPages64)
	}
	offset := len(first.Items)
	if opts.Concurrency > 1 && len(first.Items) == opts.PageLimit &&
		totalPages > 1 && totalPages-1 <= math.MaxInt/opts.PageLimit {
		pages, err = fetchConcurrent(ctx, fetch, opts, first, totalPages)
		if err != nil {
			return Result[T]{}, err
		}

		last := pages[len(pages)-1]
		lastOffset := (totalPages - 1) * opts.PageLimit
		if pageComplete(last, lastOffset, opts.PageLimit, lastPositiveTotal(pages[:len(pages)-1])) {
			return mergePages(pages, opts.KeyFunc), nil
		}
		// Follow the tail serially when the final planned page does not
		// establish that the list is complete.
		if lastOffset > math.MaxInt-len(last.Items) {
			return Result[T]{}, fmt.Errorf("pagination offset exceeds maximum supported value")
		}
		offset = lastOffset + len(last.Items)
	}

	pages, err = fetchSerial(ctx, fetch, opts, pages, offset, totalPages)
	if err != nil {
		return Result[T]{}, err
	}
	return mergePages(pages, opts.KeyFunc), nil
}

func (opts Options[T]) withDefaults() Options[T] {
	if opts.PageLimit <= 0 {
		opts.PageLimit = DefaultPageLimit
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = DefaultConcurrency
	}
	if opts.MaxPages <= 0 {
		opts.MaxPages = DefaultMaxPages
	}
	opts.MaxRetries = max(0, cmp.Or(opts.MaxRetries, DefaultMaxRetries))
	if opts.RetryBaseDelay <= 0 {
		opts.RetryBaseDelay = DefaultRetryBaseDelay
	}
	if opts.RetryMaxDelay <= 0 {
		opts.RetryMaxDelay = DefaultRetryMaxDelay
	}
	opts.JitterFraction = max(0, cmp.Or(opts.JitterFraction, DefaultJitterFraction))
	opts.ProgressDelay = max(0, cmp.Or(opts.ProgressDelay, DefaultProgressDelay))
	opts.ResourceLabel = cmp.Or(opts.ResourceLabel, "items")
	if opts.Spinner == nil {
		opts.Spinner = progress.Nop()
	}
	return opts
}

func pageComplete[T any](page Page[T], offset, limit int, knownTotal int64) bool {
	count := len(page.Items)
	if count == 0 || count > limit {
		return true
	}
	if page.TotalCount > 0 {
		return int64(count) >= page.TotalCount-int64(offset)
	}
	// A full page without a total leaves room for the list to have grown.
	return count < limit && (knownTotal <= 0 || int64(count) >= knownTotal-int64(offset))
}

func lastPositiveTotal[T any](pages []Page[T]) int64 {
	for _, page := range slices.Backward(pages) {
		if page.TotalCount > 0 {
			return page.TotalCount
		}
	}
	return 0
}

func fetchConcurrent[T any](ctx context.Context, fetch FetchPageFunc[T], opts Options[T], first Page[T], totalPages int) ([]Page[T], error) {
	pages := make([]Page[T], totalPages)
	pages[0] = first
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	completedPages, fetchedItems := 1, len(first.Items)
	var progressMu sync.Mutex
	var firstErr error
	var failedOffset int
	updateProgress := func() {
		opts.Spinner.Update(fmt.Sprintf("Fetching %s: %d/%d (%d/%d pages)...",
			opts.ResourceLabel, fetchedItems, first.TotalCount, completedPages, totalPages))
	}
	updateProgress()

	var nextPage atomic.Int64
	var wg sync.WaitGroup
	for range min(opts.Concurrency, totalPages-1) {
		wg.Go(func() {
			for workCtx.Err() == nil {
				pageIndex := nextPage.Add(1)
				if pageIndex >= int64(totalPages) {
					return
				}
				offset := int(pageIndex) * opts.PageLimit
				page, err := fetchWithRetry(workCtx, offset, opts.PageLimit, fetch, opts)
				if err != nil {
					progressMu.Lock()
					if firstErr == nil && workCtx.Err() == nil {
						firstErr, failedOffset = err, offset
						cancel()
					}
					progressMu.Unlock()
					return
				}
				pages[pageIndex] = page
				progressMu.Lock()
				completedPages++
				fetchedItems += len(page.Items)
				updateProgress()
				progressMu.Unlock()
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if firstErr != nil {
		return nil, annotatePaginationError(firstErr, completedPages, fetchedItems, totalPages, failedOffset, opts.FilterHint)
	}
	for _, page := range pages[1 : totalPages-1] {
		if count := len(page.Items); count > 0 && count < opts.PageLimit {
			return fillPageGaps(ctx, fetch, opts, pages, fetchedItems)
		}
	}
	return pages, nil
}

// fillPageGaps inserts any missing ranges between the fixed concurrent offsets.
func fillPageGaps[T any](ctx context.Context, fetch FetchPageFunc[T], opts Options[T], pages []Page[T], fetchedItems int) ([]Page[T], error) {
	ordered := make([]Page[T], 0, len(pages))
	fetchedPages := len(pages)
	effectiveTotal := lastPositiveTotal(pages)
	for i, page := range pages {
		ordered = append(ordered, page)
		count := len(page.Items)
		if i == len(pages)-1 || count == 0 || count >= opts.PageLimit {
			continue
		}
		nextStart := (i + 1) * opts.PageLimit
		for offset := i*opts.PageLimit + count; offset < nextStart; {
			// The remaining planned pages have already been fetched.
			if fetchedPages >= opts.MaxPages {
				return nil, paginationLimitError(opts, fetchedPages, fetchedItems, pages[0].TotalCount)
			}
			limit := nextStart - offset
			gapPage, err := fetchWithRetry(ctx, offset, limit, fetch, opts)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, annotatePaginationError(err, fetchedPages, fetchedItems, len(pages), offset, opts.FilterHint)
			}
			ordered = append(ordered, gapPage)
			fetchedPages++
			gapCount := len(gapPage.Items)
			fetchedItems += gapCount
			if gapPage.TotalCount > 0 {
				effectiveTotal = gapPage.TotalCount
			}
			updateSerialProgress(opts, fetchedItems, fetchedPages, effectiveTotal)
			if gapCount == 0 || gapCount > limit {
				break
			}
			offset += gapCount
		}
	}
	return ordered, nil
}

func fetchSerial[T any](ctx context.Context, fetch FetchPageFunc[T], opts Options[T], pages []Page[T], offset, totalPages int) ([]Page[T], error) {
	var seen map[string]struct{}
	if opts.KeyFunc != nil {
		seen = make(map[string]struct{})
	}
	fetchedItems := 0
	knownTotal := lastPositiveTotal(pages)
	for _, page := range pages {
		fetchedItems += len(page.Items)
		if seen != nil {
			recordPageKeys(page.Items, opts.KeyFunc, seen)
		}
	}

	limit := opts.PageLimit
	for len(pages) < opts.MaxPages {
		updateSerialProgress(opts, fetchedItems, len(pages), knownTotal)

		page, err := fetchWithRetry(ctx, offset, limit, fetch, opts)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, annotatePaginationError(err, len(pages), fetchedItems, totalPages, offset, opts.FilterHint)
		}
		// Keep the last successful response's metadata, even for an empty page.
		pages = append(pages, page)
		if pageComplete(page, offset, limit, knownTotal) || (seen != nil && recordPageKeys(page.Items, opts.KeyFunc, seen)) {
			return pages, nil
		}
		if offset > math.MaxInt-len(page.Items) {
			return nil, fmt.Errorf("pagination offset exceeds maximum supported value")
		}
		offset += len(page.Items)
		fetchedItems += len(page.Items)
		if page.TotalCount > 0 {
			knownTotal = page.TotalCount
		}
	}
	return nil, paginationLimitError(opts, len(pages), fetchedItems, knownTotal)
}

func updateSerialProgress[T any](opts Options[T], fetchedItems, fetchedPages int, totalCount int64) {
	if totalCount > 0 {
		opts.Spinner.Update(fmt.Sprintf("Fetching %s: %d/%d (%d pages)...",
			opts.ResourceLabel, fetchedItems, totalCount, fetchedPages))
		return
	}
	opts.Spinner.Update(fmt.Sprintf("Fetching %s: %d fetched (%d pages)...",
		opts.ResourceLabel, fetchedItems, fetchedPages))
}

// pagesForTotal rounds up a positive total without overflowing.
func pagesForTotal(totalCount int64, limit int) int64 {
	return (totalCount-1)/int64(limit) + 1
}

func paginationLimitError[T any](opts Options[T], pagesFetched, itemsFetched int, totalCount int64) *output.CLIError {
	details := map[string]any{
		"MaxPages":     opts.MaxPages,
		"PagesFetched": pagesFetched,
		"ItemsFetched": itemsFetched,
	}
	message := fmt.Sprintf("pagination reached the limit of %d pages before fetching all results", opts.MaxPages)
	if totalCount > 0 {
		totalPages := pagesForTotal(totalCount, opts.PageLimit)
		details["TotalPages"] = totalPages
		details["TotalCount"] = totalCount
		if totalPages > int64(opts.MaxPages) {
			message = fmt.Sprintf("pagination requires %d pages for %d items, exceeding the limit of %d pages", totalPages, totalCount, opts.MaxPages)
		}
	}
	if opts.FilterHint != "" {
		details["FilterHint"] = opts.FilterHint
	}
	return output.NewCLIError(&output.Failure{
		Code:    "INVALID_PAGINATION",
		Kind:    output.KindUsage,
		Message: message,
		Hint:    cmp.Or(opts.FilterHint, "Narrow the query with filter flags, or paginate with --offset and --limit."),
		Details: details,
	})
}

// recordPageKeys reports whether there were keys and all were previously seen.
func recordPageKeys[T any](items []T, keyFunc func(T) string, seen map[string]struct{}) bool {
	hasKey, hasNewKey := false, false
	for _, item := range items {
		key := keyFunc(item)
		if key == "" {
			continue
		}
		hasKey = true
		if _, exists := seen[key]; !exists {
			seen[key] = struct{}{}
			hasNewKey = true
		}
	}
	return hasKey && !hasNewKey
}

func mergePages[T any](pages []Page[T], keyFunc func(T) string) Result[T] {
	first, last := pages[0], pages[len(pages)-1]
	result := Result[T]{
		TotalCount:   lastPositiveTotal(pages),
		PagesFetched: len(pages),
		FirstMeta:    first.Meta,
		LastMeta:     last.Meta,
	}
	if len(pages) == 1 {
		result.Items = first.Items
		return result
	}
	if keyFunc == nil {
		for _, page := range pages {
			result.Items = append(result.Items, page.Items...)
		}
		return result
	}

	seen := make(map[string]struct{})
	pageKeys := make(map[string]struct{})
	for _, page := range pages {
		for _, item := range page.Items {
			key := keyFunc(item)
			if _, exists := seen[key]; exists {
				result.Deduplicated++
				continue
			}
			result.Items = append(result.Items, item)
			if key != "" {
				pageKeys[key] = struct{}{}
			}
		}
		maps.Copy(seen, pageKeys)
		clear(pageKeys)
	}
	return result
}

func fetchWithRetry[T any](ctx context.Context, offset, limit int, fetch FetchPageFunc[T], opts Options[T]) (Page[T], error) {
	delay := min(opts.RetryBaseDelay, opts.RetryMaxDelay)
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return Page[T]{}, err
		}
		page, err := fetch(ctx, offset, limit)
		if err == nil {
			return page, nil
		}
		if attempt >= opts.MaxRetries || !client.IsRateLimitError(err) {
			return Page[T]{}, err
		}

		timer := time.NewTimer(jitteredDelay(delay, opts.RetryMaxDelay, opts.JitterFraction))
		select {
		case <-ctx.Done():
			timer.Stop()
			return Page[T]{}, ctx.Err()
		case <-timer.C:
		}
		// Adding at most the remaining headroom avoids duration overflow.
		delay += min(delay, opts.RetryMaxDelay-delay)
	}
}

func jitteredDelay(delay, maxDelay time.Duration, fraction float64) time.Duration {
	if fraction > 0 {
		offset := float64(delay) * ((2*rand.Float64() - 1) * fraction)
		switch {
		case offset <= float64(1-delay):
			return 1
		case offset >= float64(maxDelay-delay):
			return maxDelay
		case !math.IsNaN(offset):
			return delay + time.Duration(offset)
		}
	}
	return delay
}

type annotatedPaginationError struct {
	cause      error
	classified *output.CLIError
}

func (e *annotatedPaginationError) Error() string { return e.cause.Error() }

func (e *annotatedPaginationError) Unwrap() []error { return []error{e.classified, e.cause} }

func annotatePaginationError(err error, pagesFetched, itemsFetched, totalPages, failedOffset int, filterHint string) error {
	// Some fetchers return raw SDK errors. Keep the cloud code and request ID.
	classified := output.ClassifyError(client.ClassifyCloudError(err))
	failure := *classified.Failure
	details := make(map[string]any, len(failure.Details)+5)
	maps.Copy(details, failure.Details)
	details["PagesFetched"] = pagesFetched
	details["ItemsFetched"] = itemsFetched
	details["FailedOffset"] = failedOffset
	if totalPages > 0 {
		details["TotalPages"] = totalPages
	}
	if filterHint != "" {
		details["FilterHint"] = filterHint
		failure.Hint = cmp.Or(failure.Hint, filterHint)
	}
	failure.Details = details
	return &annotatedPaginationError{
		cause:      err,
		classified: &output.CLIError{Failure: &failure, ExitCode: classified.ExitCode},
	}
}
