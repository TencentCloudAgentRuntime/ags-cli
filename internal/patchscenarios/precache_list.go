package patchscenarios

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/patchtest"
)

const precacheListScenario = "precache.list-pagination"

var precacheListAssertions = []string{
	"precache.list.offset", "precache.list.no-total", "precache.list.cursor", "precache.list.validation",
}

func runPrecacheListPagination(s *patchtest.Session) error {
	s.NoResources()
	var firstPage [2]string
	for i, page := range []struct {
		assertion string
		args      []string
		limit     int
		standard  bool
		wantTotal bool
		wantIndex int
	}{
		// Capture the service's order for the single-row pages below.
		{"precache.list.offset", []string{"--offset", "0", "--limit", "2"}, 2, true, true, -1},
		{"precache.list.offset", []string{"--offset", "0", "--limit", "1"}, 1, true, true, 0},
		{"precache.list.offset", []string{"--request", `{"Offset":0,"Limit":1}`}, 1, true, true, 0},
		{"precache.list.offset", []string{"--offset", "1", "--limit", "1"}, 1, true, true, 1},
		{"precache.list.offset", []string{"--request", `{"Offset":1,"Limit":1}`}, 1, true, true, 1},
		// Offset alone must select standard mode, even when explicitly zero.
		{"precache.list.offset", []string{"--offset", "0"}, 20, true, true, -1},
		{"precache.list.no-total", []string{"--offset", "0", "--limit", "1", "--need-total-count=false"}, 1, true, false, 0},
		{"precache.list.offset", []string{"--offset", "0", "--next-token="}, 20, true, true, -1},
		{"precache.list.offset", []string{"--request", `{"Offset":0,"NextToken":""}`}, 20, true, true, -1},
		{"precache.list.offset", []string{"--request", `{"Offset":0,"NextToken":null}`}, 20, true, true, -1},
		{"precache.list.offset", []string{"--request", `{"Offset":0,"MaxResults":null}`}, 20, true, true, -1},
		{"precache.list.cursor", []string{"--max-results", "1"}, 1, false, false, 0},
		{"precache.list.cursor", []string{"--request", `{"Offset":null,"MaxResults":1}`}, 1, false, false, 0},
		{"precache.list.cursor", []string{"--request", `{"Limit":null,"MaxResults":1}`}, 1, false, false, 0},
	} {
		result, err := precacheListCLI(s, page.args)
		if err != nil {
			return fmt.Errorf("%s: %w", page.assertion, err)
		}
		var rows []struct{ PreCacheImageId string }
		var next *string
		var total *int64
		data := result.Data
		validRows := json.Unmarshal(data["PreCacheImageList"], &rows) == nil && rows != nil && len(rows) <= page.limit
		validToken := json.Unmarshal(data["NextToken"], &next) == nil && next != nil && (!page.standard || *next == "")
		_, hasTotal := data["TotalCount"]
		validTotal := !hasTotal
		if page.wantTotal {
			validTotal = json.Unmarshal(data["TotalCount"], &total) == nil && total != nil && *total >= int64(len(rows))
		}
		if i == 0 && validRows {
			if len(rows) < 2 {
				err := errors.New("requires at least 2 pre-cache image tasks to verify positive offset pagination")
				// The runner excludes raw scenario errors from public reporting.
				fmt.Fprintln(os.Stderr, precacheListScenario+":", err)
				return err
			}
			firstPage = [2]string{rows[0].PreCacheImageId, rows[1].PreCacheImageId}
			validRows = firstPage[0] != "" && firstPage[1] != "" && firstPage[0] != firstPage[1]
		}
		if page.wantIndex >= 0 {
			validRows = validRows && len(rows) == 1 && rows[0].PreCacheImageId == firstPage[page.wantIndex]
		}
		if !page.standard {
			validToken = validToken && *next != ""
		}
		if err := s.Assert(page.assertion, result.Status == "succeeded" && result.Failure == nil &&
			validRows && validToken && validTotal); err != nil {
			return fmt.Errorf("%s (%v): %w", page.assertion, page.args, err)
		}
		if !page.standard {
			result, err := precacheListCLI(s, []string{"--max-results", "1", "--next-token", *next})
			var nextRows []struct{ PreCacheImageId string }
			var nextToken *string
			_, hasTotal := result.Data["TotalCount"]
			if assertErr := s.Assert(page.assertion, err == nil && result.Status == "succeeded" && result.Failure == nil &&
				json.Unmarshal(result.Data["PreCacheImageList"], &nextRows) == nil && len(nextRows) == 1 &&
				nextRows[0].PreCacheImageId == firstPage[1] &&
				json.Unmarshal(result.Data["NextToken"], &nextToken) == nil && nextToken != nil && !hasTotal); assertErr != nil {
				return fmt.Errorf("%s (next page after %v): %w", page.assertion, page.args, assertErr)
			}
		}
	}
	for _, args := range [][]string{
		{"--offset", "-1"}, {"--limit", "0"}, {"--limit", "101"},
		{"--offset", "0", "--max-results", "1"}, {"--limit", "10", "--next-token", "cur"},
		{"--offset", "0", "--next-token", "cur"},
		{"--request", `{"Offset":0,"MaxResults":30}`},
		{"--request", `{"Offset":-1}`},
		{"--request", `{"Offset":1.5}`},
		{"--request", `{"Offset":"0"}`},
		{"--request", `{"Limit":0}`},
		{"--request", `{"Limit":101}`},
	} {
		result, err := precacheListCLI(s, args)
		var exit *exec.ExitError
		if assertErr := s.Assert("precache.list.validation", errors.As(err, &exit) && exit.ExitCode() == 2 &&
			result.Status == "failed" && result.Failure != nil && result.Failure.Code == "INVALID_PAGINATION" &&
			result.Failure.Kind == "usage" && result.Failure.Details["RequestId"] == nil); assertErr != nil {
			return fmt.Errorf("precache.list.validation (%v): %w", args, assertErr)
		}
	}
	return nil
}

type precacheListEnvelope struct {
	Command string
	Status  string
	Data    map[string]json.RawMessage
	Failure *struct {
		Code, Kind string
		Details    map[string]any
	}
}

func precacheListCLI(s *patchtest.Session, args []string) (precacheListEnvelope, error) {
	command := append([]string{"pre-cache-image-task", "list", "-o", "json"}, args...)
	raw, err := s.CLI(s.Context, command...)
	var result precacheListEnvelope
	if json.Unmarshal(raw, &result) != nil || result.Command != "pre-cache-image-task.list" {
		return precacheListEnvelope{}, fmt.Errorf("invalid pre-cache list envelope")
	}
	return result, err
}
