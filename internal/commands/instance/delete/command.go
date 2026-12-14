package delete

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Summary aggregates per-instance delete outcomes for text and JSON rendering.
type Summary struct {
	Deleted       int
	Failed        int
	DeletedIDs    []string
	FailedIDs     []string
	AlreadyAbsent []string
}

// Data converts the summary into the command's canonical JSON shape.
func (s Summary) Data() map[string]any {
	return map[string]any{
		"Deleted":       s.Deleted,
		"Failed":        s.Failed,
		"FailedIds":     append([]string(nil), s.FailedIDs...),
		"AlreadyAbsent": append([]string(nil), s.AlreadyAbsent...),
	}
}

// Module returns this package's command module.
func Module() command.Module {
	api := apicli.DescriptorFor("instance.delete")
	generatedSpec := api.CommandSpec()
	spec := generatedSpec
	spec.Use = "delete <instance-id> [instance-id...]"
	spec.Short = "Delete instances"
	spec.Aliases = []string{"rm", "del"}
	spec.Args = []command.ArgSpec{
		{Name: "instance-id", Required: true, Repeatable: true, Description: "Sandbox instance ID."},
	}
	spec.Flags = append(spec.Flags,
		resourcewait.Flag(),
		command.FlagSpec{
			Name:     "ignore-not-found",
			Usage:    "Treat a missing instance as a successful delete",
			Type:     command.FlagBool,
			Workflow: true,
		},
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
			Default:   false,
			Workflow:  true,
		},
	)
	spec.Output = command.OutputSpec{
		DataType:    "DeleteResult",
		Description: "Delete result with workflow-level handling.",
		Effects:     []string{"delete:instance"},
	}
	spec.Failures = []string{"MISSING_REQUIRED_ARG", "REQUEST_FLAG_CONFLICT", "PARTIAL_DELETE_FAILED"}
	spec.AggregatesCloudFailures = true

	return command.Module{
		Descriptor: command.Descriptor{
			Spec: spec,
			Generated: &command.Descriptor{
				Spec:   generatedSpec,
				Groups: api.Groups,
				API:    api,
				Source: command.SourceAPICli,
			},
			Groups: api.Groups,
			API:    api,
			Source: command.SourceMixedAPI,
		},
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			cp := deps.InstanceDeletion
			if cp == nil {
				return command.Runtime{}, fmt.Errorf("instance.delete requires command.Deps.InstanceDeletion")
			}
			builder := apicli.NewRequestBuilder(api)
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					dryRun := isDryRun(req)
					skipConfirm := isYes(req)

					// Collect instance IDs to delete.
					var ids []string
					if requestFlag(req) {
						if len(req.Args) > 1 {
							return nil, output.NewUsageError("REQUEST_FLAG_CONFLICT", "--request only supports a single instance id", "Use --request for one InstanceId at a time, or pass multiple positional arguments without --request.")
						}
						apiReq, err := builder.Build(req)
						if err != nil {
							return nil, err
						}
						instanceID, _ := apiReq["InstanceId"].(string)
						if strings.TrimSpace(instanceID) == "" {
							return nil, output.NewUsageError("MISSING_REQUIRED_ARG", "missing instance id", "Provide <instance-id>.")
						}
						ids = []string{instanceID}
					} else {
						ids = req.Args
					}

					// --dry-run: preview only, no actual deletion.
					if dryRun {
						return dryRunResult(ids, deps.IO.ErrOut), nil
					}

					// Confirmation prompt (unless --yes, --non-interactive, or non-TTY stdin).
					if !skipConfirm && !deps.Globals.NonInteractive && deps.IO != nil && deps.IO.IsStdinTTY() {
						fmt.Fprintf(deps.IO.ErrOut, "The following instances will be deleted:\n")
						for _, id := range ids {
							fmt.Fprintf(deps.IO.ErrOut, "  - %s\n", id)
						}
						fmt.Fprintf(deps.IO.ErrOut, "\nProceed? [y/N] ")
						var answer string
						if _, err := fmt.Fscanln(deps.IO.In, &answer); err != nil || (answer != "y" && answer != "Y") {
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
					if waitRequested && deps.Instances == nil {
						return nil, fmt.Errorf("instance.delete --wait requires GetInstance support")
					}

					acceptedIDs := make([]string, 0, len(ids))
					for _, instanceID := range ids {
						item, itemWarnings, err := deleteOne(ctx, cp, deps.NotFound, instanceID, ignoreNotFound(req))
						warnings = append(warnings, itemWarnings...)
						if err != nil {
							summary.Failed++
							summary.FailedIDs = append(summary.FailedIDs, instanceID)
							warnings = append(warnings, fmt.Sprintf("Failed to delete %s: %v", instanceID, err))
							continue
						}
						summary.AlreadyAbsent = append(summary.AlreadyAbsent, item.AlreadyAbsent...)
						if item.Deleted > 0 && waitRequested {
							acceptedIDs = append(acceptedIDs, instanceID)
							continue
						}
						summary.Deleted += item.Deleted
						summary.DeletedIDs = append(summary.DeletedIDs, item.DeletedIDs...)
					}

					if waitRequested {
						options := resourcewait.OptionsFromDeps(deps)
						for _, instanceID := range acceptedIDs {
							_, err := resourcewait.WaitForInstanceWithPolicy(
								ctx,
								instanceID,
								deps.Instances.GetInstance,
								resourcewait.InstancePolicy(resourcewait.OperationDelete),
								options,
							)
							if err != nil {
								summary.Failed++
								summary.FailedIDs = append(summary.FailedIDs, instanceID)
								warnings = append(warnings, fmt.Sprintf("Failed waiting for %s to be deleted: %v", instanceID, err))
								continue
							}
							summary.Deleted++
							summary.DeletedIDs = append(summary.DeletedIDs, instanceID)
						}
					}
					return resultFromSummary(summary, warnings, deps.IO.ErrOut), nil
				}),
			}, nil
		},
	}
}

func deleteOne(ctx context.Context, cp command.InstanceDeleter, classifier command.NotFoundClassifier, instanceID string, ignoreMissing bool) (Summary, []string, error) {
	if err := cp.DeleteInstance(ctx, instanceID); err != nil {
		if ignoreMissing && isNotFound(classifier, err) {
			return Summary{AlreadyAbsent: []string{instanceID}}, []string{fmt.Sprintf("Instance %s: AlreadyAbsent", instanceID)}, nil
		}
		return Summary{}, nil, err
	}
	return Summary{Deleted: 1, DeletedIDs: []string{instanceID}}, nil, nil
}

func resultFromSummary(summary Summary, warnings []string, errOut io.Writer) *command.Result {
	result := &command.Result{
		Data:     summary.Data(),
		Warnings: warnings,
		Text: func(w io.Writer) {
			for _, id := range summary.DeletedIDs {
				fmt.Fprintf(w, "Instance deleted: %s\n", id)
			}
			for _, id := range summary.AlreadyAbsent {
				fmt.Fprintf(errOut, "Instance %s not found (ignored)\n", id)
			}
			if summary.Failed > 0 {
				fmt.Fprintf(errOut, "failed to delete %d instance(s)\n", summary.Failed)
			}
		},
	}
	if summary.Failed > 0 {
		result.Failure = &output.Failure{
			Code:    "PARTIAL_DELETE_FAILED",
			Kind:    output.KindPartialSuccess,
			Message: "failed to delete one or more instances",
			Hint:    "Inspect Data.FailedIds and retry failed instance IDs.",
		}
		result.ExitCode = output.ExitPartialSuccess
	}
	return result
}

func requestFlag(req command.Request) bool {
	flag, ok := req.Flags["request"]
	return ok && flag.Changed && strings.TrimSpace(flag.String) != ""
}

func ignoreNotFound(req command.Request) bool {
	flag, ok := req.Flags["ignore-not-found"]
	return ok && flag.Changed && flag.Bool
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
			fmt.Fprintln(w, "Dry run — the following instances would be deleted:")
			for _, id := range ids {
				fmt.Fprintf(w, "  - %s\n", id)
			}
			fmt.Fprintln(w, "\nNo changes were made.")
		},
	}
}

func isNotFound(classifier command.NotFoundClassifier, err error) bool {
	return classifier != nil && classifier.IsNotFound(err)
}
