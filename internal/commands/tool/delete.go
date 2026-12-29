package tool

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

// Summary aggregates per-tool delete outcomes for text and JSON rendering.
type Summary struct {
	Deleted    int
	Failed     int
	DeletedIDs []string
	FailedIDs  []string
}

// Data converts the summary into the command's canonical JSON shape.
func (s Summary) Data() map[string]any {
	data := map[string]any{"Deleted": s.Deleted, "Failed": s.Failed}
	if len(s.FailedIDs) > 0 {
		data["FailedIds"] = append([]string(nil), s.FailedIDs...)
	}
	return data
}

func deleteDef() command.Def {
	api := apicli.BindingFor("tool.delete")
	spec := api.CommandSpec()
	spec.Use = "delete <tool-id> [tool-id...]"
	spec.Args = []command.ArgSpec{
		{Name: "tool-id", Required: true, Repeatable: true, Description: "Sandbox tool ID."},
	}
	spec.Flags = append(spec.Flags,
		resourcewait.Flag(),
		command.FlagSpec{
			Name:     "dry-run",
			Usage:    "List resources that would be deleted without actually executing the deletion",
			Type:     command.FlagBool,
			Workflow: true,
		},
		command.FlagSpec{
			Name:      "yes",
			Shorthand: "y",
			Usage:     "Skip confirmation prompt",
			Type:      command.FlagBool,
			Workflow:  true,
		},
	)
	spec.Output.DataType = "DeleteData"
	spec.Output.Description = "Delete result with multi-tool handling."
	spec.Failures = []string{"MISSING_REQUIRED_ARG", "REQUEST_FLAG_CONFLICT", "PARTIAL_DELETE_FAILED"}

	return apicli.Mixed(api, spec, func(deps command.Deps) (command.Runtime, error) {
		deps = deps.WithDefaults()
		cp := deps.ToolDeletion
		if cp == nil {
			return command.Runtime{}, fmt.Errorf("tool.delete requires command.Deps.ToolDeletion")
		}
		builder := apicli.NewRequestBuilder(api)
		return command.Runtime{
			Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				dryRun := isDryRun(req)
				skipConfirm := isYes(req)

				requestMode := req.HasRequest()
				var ids []string
				if req.HasRequest() {
					if len(req.Args) > 1 {
						return nil, output.NewError(failure.RequestFlagConflict, "--request only supports a single tool id", "Use --request for one ToolId at a time, or pass multiple positional arguments without --request.")
					}
					apiReq, err := builder.Build(req)
					if err != nil {
						return nil, err
					}
					toolID, _ := apiReq["ToolId"].(string)
					if strings.TrimSpace(toolID) == "" {
						return nil, output.NewError(failure.MissingRequiredArg, "missing tool id", "Provide <tool-id>.")
					}
					ids = []string{toolID}
				} else {
					ids = req.Args
				}

				// --dry-run: preview only, no actual deletion.
				if dryRun {
					return dryRunResult(ids, deps.IO.ErrOut), nil
				}

				if !skipConfirm && deps.NeedsDeleteConfirmation() {
					fmt.Fprintf(deps.IO.ErrOut, "The following tools will be deleted:\n")
					for _, id := range ids {
						fmt.Fprintf(deps.IO.ErrOut, "  - %s\n", id)
					}
					fmt.Fprintf(deps.IO.ErrOut, "\nProceed? [y/N] ")
					if !req.ReadConfirmation(deps) {
						return &command.Result{
							Data: map[string]any{"Cancelled": true},
							Text: func(w io.Writer) { fmt.Fprintln(w, "Cancelled.") },
						}, nil
					}
				}

				// Execute deletion.
				summary := Summary{}
				var warnings []string
				waitRequested := resourcewait.Requested(req)
				if waitRequested {
					if deps.Tools == nil {
						return nil, fmt.Errorf("tool.delete --wait requires GetTool support")
					}
					if deps.NotFound == nil {
						return nil, fmt.Errorf("tool.delete --wait requires not-found classification support")
					}
				}

				acceptedIDs := make([]string, 0, len(ids))
				for _, toolID := range ids {
					if err := cp.DeleteTool(ctx, toolID); err != nil {
						if requestMode {
							return nil, err
						}
						summary.Failed++
						summary.FailedIDs = append(summary.FailedIDs, toolID)
						warnings = append(warnings, fmt.Sprintf("failed to delete %s: %v", toolID, err))
						continue
					}
					if waitRequested {
						acceptedIDs = append(acceptedIDs, toolID)
						continue
					}
					summary.Deleted++
					summary.DeletedIDs = append(summary.DeletedIDs, toolID)
				}

				if waitRequested {
					options := resourcewait.OptionsFromDeps(deps)
					options.IsNotFound = deps.NotFound.IsNotFound
					for _, toolID := range acceptedIDs {
						_, err := resourcewait.WaitForToolWithPolicy(
							ctx,
							toolID,
							deps.Tools.GetTool,
							resourcewait.ToolPolicy(resourcewait.OperationDelete),
							options,
						)
						if err != nil {
							if requestMode {
								return nil, err
							}
							summary.Failed++
							summary.FailedIDs = append(summary.FailedIDs, toolID)
							warnings = append(warnings, fmt.Sprintf("failed waiting for %s to be deleted: %v", toolID, err))
							continue
						}
						summary.Deleted++
						summary.DeletedIDs = append(summary.DeletedIDs, toolID)
					}
				}
				return resultFromSummary(summary, warnings, deps.IO.ErrOut, deps.Redactor()), nil
			}),
		}, nil
	})
}

func resultFromSummary(summary Summary, warnings []string, errOut io.Writer, r redact.Redactor) *command.Result {
	// Text may run after the request's secret scope has closed.
	textWarnings := r.SanitizeWarnings(warnings)
	result := &command.Result{
		Data:     summary.Data(),
		Warnings: warnings,
		Text: func(w io.Writer) {
			for _, toolID := range summary.DeletedIDs {
				fmt.Fprintf(w, "Tool deleted: %s\n", toolID)
			}
			for _, warning := range textWarnings {
				fmt.Fprintf(errOut, "Warning: %s\n", warning)
			}
		},
	}
	if summary.Failed > 0 {
		result.Failure = &output.Failure{
			Code:    string(failure.PartialDeleteFailed),
			Kind:    output.KindPartialSuccess,
			Message: "failed to delete one or more tools",
			Hint:    "Inspect Data.FailedIds and retry failed tool IDs.",
		}
		result.ExitCode = output.ExitPartialSuccess
	}
	return result
}

func isDryRun(req command.Request) bool {
	flag, ok := req.Flags["dry-run"]
	return ok && flag.Changed && flag.Bool
}

func isYes(req command.Request) bool {
	flag, ok := req.Flags["yes"]
	return ok && flag.Changed && flag.Bool
}

func dryRunResult(ids []string, errOut io.Writer) *command.Result {
	return &command.Result{
		Data: map[string]any{
			"DryRun":      true,
			"WouldDelete": ids,
		},
		Text: func(w io.Writer) {
			fmt.Fprintln(w, "Dry run — the following tools would be deleted:")
			for _, id := range ids {
				fmt.Fprintf(w, "  - %s\n", id)
			}
			fmt.Fprintln(w, "\nNo changes were made.")
		},
	}
}
