// Package instanceview formats sandbox instance responses.
package instanceview

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
)

// KeyValue is one row in the text details view.
type KeyValue struct {
	Key   string
	Value string
}

// CanonicalData supplies the published defaults while retaining optional fields
// (including explicit nulls such as UpdateTime) and nested wire extensions.
func CanonicalData(instance apivalue.Object) map[string]any {
	data := map[string]any{}
	for _, field := range []string{"InstanceId", "ToolId", "ToolName", "Status", "ExpiresAt", "StopReason", "CreateTime", "NetworkMode", "AuthMode"} {
		data[field] = instance.String(field)
	}
	for _, field := range []string{"Persistent", "TimeoutSeconds", "MountOptions", "CustomConfiguration", "Metadata"} {
		data[field] = instance[field]
	}
	return apivalue.ExtendResponse(data, instance)
}

// PrintKV renders aligned key/value rows for text output.
func PrintKV(w io.Writer, pairs []KeyValue) {
	maxLen := 0
	for _, kv := range pairs {
		if len(kv.Key) > maxLen {
			maxLen = len(kv.Key)
		}
	}
	for _, kv := range pairs {
		fmt.Fprintf(w, "%-*s  %s\n", maxLen, kv.Key+":", kv.Value)
	}
}

// PrintTableWithPagination renders tabular rows and appends a pagination hint
// when not all rows are shown.
func PrintTableWithPagination(w io.Writer, headers []string, rows [][]string, shown, total int) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, row := range rows {
		fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	_ = tw.Flush()
	if total > shown {
		fmt.Fprintf(w, "\nShowing %d of %d items (use --offset and --limit for pagination)\n", shown, total)
	}
}

// MountOptionsSummary returns a compact comma-separated mount name list.
func MountOptionsSummary(opts []apivalue.Object) string {
	if len(opts) == 0 {
		return "-"
	}
	var parts []string
	for _, opt := range opts {
		parts = append(parts, opt.String("Name"))
	}
	return strings.Join(parts, ", ")
}

// MountOptionsDetail returns the multi-line mount detail block used by text
// output.
func MountOptionsDetail(opts []apivalue.Object) string {
	if len(opts) == 0 {
		return ""
	}

	var lines []string
	for i, opt := range opts {
		lines = append(lines, fmt.Sprintf("\n  [%d] %s", i+1, opt.String("Name")))
		lines = append(lines, fmt.Sprintf("      MountPath: %s", valueOrDefault(opt.String("MountPath"), "(default)")))
		if value := opt.String("SubPath"); value != "" {
			lines = append(lines, fmt.Sprintf("      SubPath:   %s", value))
		}
		readOnly := "(default)"
		if value, ok := opt["ReadOnly"].(bool); ok {
			readOnly = fmt.Sprintf("%t", value)
		}
		lines = append(lines, fmt.Sprintf("      ReadOnly:  %s", readOnly))
	}
	return strings.Join(lines, "\n")
}

// Timeout formats a timeout in seconds as s/m/h when evenly divisible.
func Timeout(seconds uint64) string {
	if seconds >= 3600 && seconds%3600 == 0 {
		return fmt.Sprintf("%dh", seconds/3600)
	}
	if seconds >= 60 && seconds%60 == 0 {
		return fmt.Sprintf("%dm", seconds/60)
	}
	return fmt.Sprintf("%ds", seconds)
}

// TimeShort formats an RFC3339 timestamp for compact text tables.
func TimeShort(isoTime string) string {
	if isoTime == "" {
		return "-"
	}
	t, err := time.Parse(time.RFC3339, isoTime)
	if err != nil {
		return isoTime
	}
	return t.Local().Format("01-02 15:04")
}

func valueOrDefault(value, defaultValue string) string {
	if value == "" {
		return defaultValue
	}
	return value
}
