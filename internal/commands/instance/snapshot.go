package instance

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

// snapshotDef adds snapshot validation and text output to a generated API command.
func snapshotDef(api command.APIBinding) command.Def {
	spec := api.CommandSpec()
	switch api.Spec.ID {
	case "instance.snapshot.create":
		spec.Failures = []string{"INTERNAL_ERROR"}
	case "instance.snapshot.list":
		spec.Failures = []string{"INVALID_PAGINATION"}
	}
	if api.Spec.ID == "instance.snapshot.delete" {
		spec.Failures = []string{"MISSING_REQUIRED_ARG"}
		spec.Flags = append(spec.Flags, command.FlagSpec{
			Name: "yes", Shorthand: "y", Usage: "Skip confirmation prompt",
			Type: command.FlagBool, Default: false, Workflow: true,
		})
	}
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		deps := call.Deps
		apiReq := req
		if api.Spec.ID == "instance.snapshot.delete" {
			apiReq.Flags = maps.Clone(req.Flags)
			delete(apiReq.Flags, "yes")
		}
		request, err := call.Builder.Build(apiReq)
		if err != nil {
			return nil, err
		}
		if api.Spec.ID == "instance.snapshot.list" {
			if err := validatePagination(request); err != nil {
				return nil, err
			}
		}
		if api.Spec.ID == "instance.snapshot.delete" && !req.Flags["yes"].Bool && !deps.Globals.NonInteractive && deps.IO.IsStdinTTY() {
			fmt.Fprintf(deps.IO.ErrOut, "The following snapshot will be deleted:\n  - %s\n\nProceed? [y/N] ", request["SnapshotId"])
			var answer string
			if _, err := fmt.Fscanln(deps.IO.In, &answer); err != nil || (answer != "y" && answer != "Y") {
				return &command.Result{
					Data: map[string]any{"Cancelled": true},
					Text: func(w io.Writer) { fmt.Fprintln(w, "Cancelled.") },
				}, nil
			}
		}
		result, err := call.Executor.Execute(ctx, request)
		if err != nil {
			return nil, err
		}
		response, err := apivalue.Decode(result.Data)
		if err != nil {
			return nil, err
		}
		switch api.Spec.ID {
		case "instance.snapshot.create":
			snapshot := response.Object("Snapshot")
			if snapshot == nil || snapshot.String("SnapshotId") == "" {
				return nil, output.NewCLIError(&output.Failure{
					Code:    "INTERNAL_ERROR",
					Kind:    output.KindGenericError,
					Message: "snapshot response is missing SnapshotId",
					Hint:    "Rerun with --debug. If the issue persists, inspect the control-plane response.",
				})
			}
			result.Effects = append(result.Effects, output.Effect{Kind: "create", Resource: "snapshot", Id: snapshot.String("SnapshotId")})
			result.Text = func(w io.Writer) { renderSnapshot(w, snapshot) }
		case "instance.snapshot.list":
			snapshots, err := response.ReadObjects("SnapshotSet")
			if err != nil {
				return nil, err
			}
			result.Text = func(w io.Writer) { renderSnapshotList(w, snapshots, response) }
		case "instance.snapshot.delete":
			id, _ := request["SnapshotId"].(string)
			result.Effects = append(result.Effects, output.Effect{Kind: "delete", Resource: "snapshot", Id: id})
			result.Text = func(w io.Writer) { fmt.Fprintf(w, "Snapshot deletion requested: %s\n", id) }
		}
		return result, nil
	})
}

func validatePagination(request map[string]any) error {
	offset, ok := paginationInteger(request["Offset"])
	if !ok || offset < 0 {
		return output.NewUsageError("INVALID_PAGINATION", "Offset must be a non-negative 64-bit integer", "Use --offset >= 0, or omit Offset.")
	}
	limit, ok := paginationInteger(request["Limit"])
	if !ok || limit < 0 || limit > 100 {
		return output.NewUsageError("INVALID_PAGINATION", "Limit must be an integer between 0 and 100", "Use --limit from 1 to 100; omit it or use 0 to leave this page-size option unset.")
	}
	maxResults, ok := paginationInteger(request["MaxResults"])
	if !ok || maxResults < 0 || maxResults > 100 {
		return output.NewUsageError("INVALID_PAGINATION", "MaxResults must be an integer between 0 and 100", "Use --max-results from 1 to 100; omit it or use 0 to leave this page-size option unset.")
	}
	next, _ := request["NextToken"].(string)
	if next != "" && offset > 0 {
		return output.NewUsageError("INVALID_PAGINATION", "NextToken cannot be combined with a positive Offset", "Use --next-token without a positive --offset.")
	}
	if maxResults > 0 && (offset > 0 || limit > 0) {
		return output.NewUsageError("INVALID_PAGINATION", "positive MaxResults cannot be combined with positive Offset or Limit", "Use --max-results without positive --offset or --limit values.")
	}
	return nil
}

func paginationInteger(value any) (int64, bool) {
	switch value := value.(type) {
	case nil:
		return 0, true
	case int:
		return int64(value), true
	case int64:
		return value, true
	case json.Number:
		n, err := value.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

func renderSnapshot(w io.Writer, snapshot apivalue.Object) {
	fields := []string{"SnapshotId", "SnapshotName", "SourceInstanceId", "MemoryIncluded", "Status", "StatusReason", "Tags", "CreateTime", "UpdateTime"}
	pairs := make([]textview.KeyValue, 0, len(fields))
	for _, field := range fields {
		if _, present := snapshot[field]; present {
			pairs = append(pairs, textview.KeyValue{Key: field, Value: snapshot.Display(field)})
		}
	}
	textview.PrintKV(w, pairs)
}

func renderSnapshotList(w io.Writer, snapshots []apivalue.Object, response apivalue.Object) {
	fields := []string{"SnapshotId", "SnapshotName", "SourceInstanceId", "MemoryIncluded", "Status", "CreateTime"}
	rows := make([][]string, 0, len(snapshots))
	for _, snapshot := range snapshots {
		row := make([]string, 0, len(fields))
		for _, field := range fields {
			row = append(row, snapshot.Display(field))
		}
		rows = append(rows, row)
	}
	textview.PrintTable(w, fields, rows)
	if _, present := response["TotalCount"]; present {
		fmt.Fprintf(w, "\nShowing %d of %s snapshots\n", len(snapshots), response.Display("TotalCount"))
	}
	if next := response.String("NextToken"); next != "" {
		fmt.Fprintf(w, "NextToken: %s\n", next)
	}
}
