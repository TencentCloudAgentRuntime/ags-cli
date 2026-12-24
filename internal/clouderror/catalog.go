// Package clouderror shares the public AGS error catalog between SDK
// classification and offline explanations.
package clouderror

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Entry describes a Cloud API error and its CLI exit behavior.
type Entry struct {
	Code      string
	Kind      string
	ExitCode  int // Derived from Kind using the CLI exit contract.
	Retryable bool
	Meaning   string
	Fix       []string
	Related   []string
}

// Public AGS codes from Tencent Cloud product 1814, pages 132222 and 124832,
// plus service codes observed in sandbox creation and image preparation.
//
//go:embed catalog.json
var catalogJSON string

var catalog = sync.OnceValue(func() map[string]Entry {
	var entries []Entry
	if err := json.Unmarshal([]byte(catalogJSON), &entries); err != nil {
		panic(err)
	}
	index := make(map[string]Entry, len(entries))
	for _, entry := range entries {
		entry.ExitCode = output.ExitCodeForKind(entry.Kind)
		index[strings.ToLower(entry.Code)] = entry
	}
	return index
})

// Lookup returns an independent explanation. A family match keeps the
// caller's spelling because the service owns the unknown suffix.
func Lookup(code string) Entry {
	key := strings.ToLower(code)
	index := catalog()
	entry, ok := index[key]
	if !ok {
		family, _, _ := strings.Cut(key, ".")
		if strings.HasPrefix(key, "resourceinsufficient.subnetip.") {
			family = "resourceinsufficient.subnetip"
		}
		entry, ok = index[family]
		switch {
		case family == "operationdenied":
			entry = Entry{
				Kind:    output.KindConflict,
				Meaning: "The service denied the requested operation.",
				Fix:     []string{"Check the resource state and operation prerequisites."},
				Related: []string{"agr status"},
			}
		case family == "failedoperation":
			// Specific operation failures can require configuration changes.
			entry.Retryable = false
			entry.Fix = []string{"Check the operation status and service message before retrying. Keep the RequestId for support."}
		case !ok:
			entry = Entry{
				Kind:    output.KindGenericError,
				Meaning: "This error code is not registered in AGR CLI.",
				Fix:     []string{"Check the service message and retain the RequestId for support."},
				Related: []string{"agr status"},
			}
		}
		entry.Code = code
		entry.ExitCode = output.ExitCodeForKind(entry.Kind)
	}
	entry.Fix = slices.Clone(entry.Fix)
	entry.Related = slices.Clone(entry.Related)
	return entry
}
