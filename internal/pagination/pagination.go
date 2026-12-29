// Package pagination fetches offset-based API pages with a single coordinator
// and bounded concurrency. Each response carries its requested offset and limit
// and covers [offset, offset+len(items)). The coordinator alone owns the
// segments, pending requests, totals, end markers, counters, and progress.
// Workers only fetch with retry and send their responses to the coordinator.
//
// The frontier F is the end of the contiguous prefix starting at zero. In
// offset order, each nonempty segment starting at or before F extends it to
// max(F, offset+len(items)). maxTotal is the largest positive TotalCount seen
// in any response, regardless of completion order. A short response or a
// positive total certifies an end at offset+len(items). An oversized response
// also certifies an end when it exceeds the configured page limit. A full page
// without a positive total leaves its end uncertified. Empty responses mark
// emptyAt[offset] and retain their metadata.
//
// Once no requests are pending, fetching stops if and only if emptyAt[F] or
// (F >= maxTotal && endsAt[F]). At an empty frontier, the coordinator issues
// no new requests at or past F. It still merges any segments already fetched
// past F in offset order. Below maxTotal the coordinator fills gaps and the
// known tail concurrently. Beyond it, at most one tail probe runs at a time.
//
// Page zero is always fetched serially. A single-page query, empty page zero,
// or oversized page zero returns immediately. A short initial page caps
// concurrency at one, since the server may cap page sizes throughout the list.
// A server that omits its total on a short page before revealing any larger
// total is treated as exhausted at that page.
package pagination

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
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
	Items []T
	// TotalCount is the last positive count from a nonempty response in offset
	// order. It is zero when no nonempty response reports a positive count.
	TotalCount   int64
	PagesFetched int
	Deduplicated int
	FirstMeta    any
	LastMeta     any
}

type segment[T any] struct {
	off, lim int
	Page[T]
}

type coordinator[T any] struct {
	segs                                   []segment[T] // sorted by offset
	pending                                map[int]int  // requested offsets and limits
	maxTotal                               int64
	endsAt                                 map[int]bool
	emptyAt                                map[int]any // membership also tracks empty responses with nil metadata
	requests, completedPages, fetchedItems int
}

// FetchAll fetches and merges pages in offset order. A failed page fetch after
// the initial probe includes progress details.
func FetchAll[T any](ctx context.Context, fetch FetchPageFunc[T], opts Options[T]) (Result[T], error) {
	opts = opts.withDefaults()
	defer opts.Spinner.Cleanup()
	opts.Spinner.StartAfter(opts.ProgressDelay, fmt.Sprintf("Fetching %s...", opts.ResourceLabel))

	// Initialize lazy SDK clients before launching workers.
	first, err := fetchWithRetry(ctx, 0, opts.PageLimit, fetch, opts)
	if err != nil {
		return Result[T]{}, err
	}
	r := coordinator[T]{
		pending:  make(map[int]int),
		endsAt:   make(map[int]bool),
		emptyAt:  make(map[int]any),
		requests: 1,
	}
	r.fold(segment[T]{lim: opts.PageLimit, Page: first}, opts)
	n := len(first.Items)
	if opts.SinglePageOnly || n == 0 || n > opts.PageLimit {
		return r.merge(opts.KeyFunc), nil
	}
	if first.TotalCount > int64(n) && pagesForTotal(first.TotalCount, opts.PageLimit) > int64(opts.MaxPages) {
		return Result[T]{}, paginationLimitError(opts, 1, n, first.TotalCount)
	}
	if int64(n) >= r.maxTotal && r.endsAt[n] {
		return r.merge(opts.KeyFunc), nil
	}

	concurrency := min(opts.Concurrency, opts.MaxPages)
	if n < opts.PageLimit {
		concurrency = 1
	}
	if err := r.run(ctx, fetch, opts, concurrency); err != nil {
		return Result[T]{}, err
	}
	return r.merge(opts.KeyFunc), nil
}

func (r *coordinator[T]) run(ctx context.Context, fetch FetchPageFunc[T], opts Options[T], concurrency int) error {
	type response struct {
		segment[T]
		err error
	}
	// Each pending request can send once, including after cancellation.
	responses := make(chan response, concurrency)
	workCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		for len(r.pending) < concurrency {
			if r.requests >= opts.MaxPages {
				break
			}
			off, lim, ok := r.next(opts.PageLimit)
			if !ok {
				break
			}
			if off > math.MaxInt-lim {
				return fmt.Errorf("pagination offset exceeds maximum supported value")
			}
			r.requests++
			r.pending[off] = lim
			wg.Go(func() {
				page, err := fetchWithRetry(workCtx, off, lim, fetch, opts)
				responses <- response{segment[T]{off: off, lim: lim, Page: page}, err}
			})
		}

		if len(r.pending) == 0 {
			if r.complete() {
				return nil
			}
			return paginationLimitError(opts, r.completedPages, r.fetchedItems, r.maxTotal)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case res := <-responses:
			delete(r.pending, res.off)
			if res.err != nil {
				cancel()
				wg.Wait()
				if err := ctx.Err(); err != nil {
					return err
				}
				// Preserve a worker failure if a sibling returned cancellation
				// first, including cancellation caused by a request-local deadline.
				if isCancellation(res.err) {
					for len(responses) > 0 {
						sibling := <-responses
						if sibling.err != nil && !isCancellation(sibling.err) {
							res = sibling
							break
						}
					}
				}
				totalPages := 0
				if r.maxTotal > 0 {
					totalPages = int(min(pagesForTotal(r.maxTotal, opts.PageLimit), math.MaxInt))
				}
				return annotatePaginationError(res.err, r.completedPages, r.fetchedItems, totalPages, res.off, opts.FilterHint)
			}
			if res.off > math.MaxInt-len(res.Items) {
				return fmt.Errorf("pagination offset exceeds maximum supported value")
			}
			r.fold(res.segment, opts)
		}
	}
}

func isCancellation(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (r *coordinator[T]) frontier() (end int) {
	for _, s := range r.segs {
		if s.off > end {
			break
		}
		end = max(end, s.off+len(s.Items))
	}
	return end
}

func (r *coordinator[T]) complete() bool {
	frontier := r.frontier()
	_, empty := r.emptyAt[frontier]
	return empty || (int64(frontier) >= r.maxTotal && r.endsAt[frontier])
}

func (r *coordinator[T]) next(pageLimit int) (off, lim int, ok bool) {
	f := r.frontier()
	if _, empty := r.emptyAt[f]; empty {
		return 0, 0, false
	}

	type interval struct{ start, end int }
	var occupied []interval
	for _, s := range r.segs {
		if s.off > f {
			occupied = append(occupied, interval{s.off, s.off + len(s.Items)})
		}
	}
	for off, lim := range r.pending {
		occupied = append(occupied, interval{off, off + lim})
	}
	slices.SortFunc(occupied, func(a, b interval) int { return cmp.Compare(a.start, b.start) })
	c, limit := f, pageLimit
	for _, in := range occupied {
		if in.start > c {
			limit = min(limit, in.start-c)
			break
		}
		c = max(c, in.end)
	}
	minEmpty, hasMinEmpty := 0, false
	for emptyOff := range r.emptyAt {
		if emptyOff > f && (!hasMinEmpty || emptyOff < minEmpty) {
			minEmpty, hasMinEmpty = emptyOff, true
		}
	}
	if int64(c) < r.maxTotal {
		// Wait for in-flight requests before probing at or beyond a known empty offset.
		if !hasMinEmpty || c < minEmpty {
			if hasMinEmpty {
				limit = min(limit, minEmpty-c)
			}
			return c, limit, true
		}
	}
	if len(r.pending) == 0 && (int64(f) < r.maxTotal || !r.endsAt[f]) {
		return f, pageLimit, true
	}
	return 0, 0, false
}

func (r *coordinator[T]) fold(s segment[T], opts Options[T]) {
	r.completedPages++
	n := len(s.Items)
	r.fetchedItems += n
	r.maxTotal = max(r.maxTotal, s.TotalCount)
	if n == 0 {
		r.emptyAt[s.off] = s.Meta
	} else {
		i, _ := slices.BinarySearchFunc(r.segs, s.off, func(seg segment[T], off int) int {
			return cmp.Compare(seg.off, off)
		})
		r.segs = slices.Insert(r.segs, i, s)
		if n < s.lim || s.TotalCount > 0 || n > opts.PageLimit {
			r.endsAt[s.off+n] = true
		}
	}

	if r.maxTotal > 0 {
		pages := max(int64(r.completedPages), pagesForTotal(r.maxTotal, opts.PageLimit))
		opts.Spinner.Update(fmt.Sprintf("Fetching %s: %d/%d (%d/%d pages)...",
			opts.ResourceLabel, r.fetchedItems, r.maxTotal, r.completedPages, pages))
	} else {
		opts.Spinner.Update(fmt.Sprintf("Fetching %s: %d fetched (%d pages)...",
			opts.ResourceLabel, r.fetchedItems, r.completedPages))
	}
}

func (r *coordinator[T]) merge(keyFunc func(T) string) Result[T] {
	result := Result[T]{PagesFetched: r.completedPages, FirstMeta: r.emptyAt[0]}
	lastOffset := -1
	if len(r.segs) > 0 {
		result.FirstMeta = r.segs[0].Meta
		last := r.segs[len(r.segs)-1]
		lastOffset, result.LastMeta = last.off, last.Meta
	}
	for off, meta := range r.emptyAt {
		if off > lastOffset {
			lastOffset, result.LastMeta = off, meta
		}
	}
	if r.completedPages == 1 && len(r.segs) == 1 {
		result.Items = r.segs[0].Items
		result.TotalCount = max(0, r.segs[0].TotalCount)
		return result
	}

	seen := make(map[string]struct{})
	pageKeys := make(map[string]struct{})
	for _, s := range r.segs {
		if s.TotalCount > 0 {
			result.TotalCount = s.TotalCount
		}
		if keyFunc == nil {
			result.Items = append(result.Items, s.Items...)
			continue
		}
		for _, item := range s.Items {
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
		Code:    string(failure.InvalidPagination),
		Kind:    output.KindUsage,
		Message: message,
		Hint:    cmp.Or(opts.FilterHint, "Narrow the query with filter flags, or paginate with --offset and --limit."),
		Details: details,
	})
}

func fetchWithRetry[T any](ctx context.Context, offset, limit int, fetch FetchPageFunc[T], opts Options[T]) (Page[T], error) {
	delay := min(opts.RetryBaseDelay, opts.RetryMaxDelay)
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return Page[T]{}, err
		}
		page, err := fetch(ctx, offset, limit)
		if err == nil {
			observe.Emit(ctx, observe.PageFetched, int64(len(page.Items)))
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
