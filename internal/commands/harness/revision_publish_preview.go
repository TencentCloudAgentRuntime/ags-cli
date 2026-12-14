//go:build preview

package harness

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
)

// revisionPublishDef wraps PublishHarnessRevision and can wait for an ongoing publish.
func revisionPublishDef() command.Def {
	return harnesscli.Mixed(apicli.BindingFor("harness.revision.publish"), func(spec *command.Spec) {
		spec.Flags = append(spec.Flags, resourcewait.Flag())
		spec.Failures = append(append(harnesscli.RevisionFailureCodes(), "INVALID_POSITIONAL_ARG"), resourcewait.FailureCodes()...)
		spec.Output.DataType = "HarnessRevisionPublishData"
		spec.Output.Description = "Target revision after publishing was accepted, or its final state with --wait."
	}, runRevisionPublish)
}

func runRevisionPublish(ctx context.Context, req command.Request, env harnesscli.Env) (*command.Result, error) {
	request, err := env.Builder.Build(harnesscli.WithoutFlags(req, "wait"))
	if err != nil {
		return nil, err
	}
	harnessID, _ := request["HarnessId"].(string)
	revisionNumber, err := harnesscli.RevisionNumber(request["Revision"])
	if err != nil {
		return nil, err
	}
	return publishRevision(ctx, req, env, harnessID, revisionNumber)
}

// publishRevision publishes one revision with the shared already-published and wait
// semantics; revision create --publish reuses it.
func publishRevision(ctx context.Context, req command.Request, env harnesscli.Env, harnessID string, revisionNumber int64) (*command.Result, error) {
	current, err := env.Client.Revision(ctx, harnessID, revisionNumber)
	if err != nil {
		return nil, err
	}
	status := current.String("Status")
	if status == "PUBLISHED" {
		return &command.Result{
			Data: map[string]any{"HarnessRevision": current, "AlreadyPublished": true},
			Text: func(w io.Writer) {
				fmt.Fprintf(w, "Revision %d of %s is already PUBLISHED; nothing to do.\n", revisionNumber, harnessID)
			},
			MetaExtra: map[string]any{"Action": "PublishHarnessRevision", "Skipped": "AlreadyPublished"},
		}, nil
	}
	var result *command.Result
	revision := current
	data := map[string]any{"AlreadyPublished": false}
	if status == "PUBLISHING" {
		result = &command.Result{MetaExtra: map[string]any{"Action": "PublishHarnessRevision", "Skipped": "AlreadyPublishing"}}
	} else {
		mutation, response, err := env.Execute(ctx, map[string]any{"HarnessId": harnessID, "Revision": revisionNumber})
		if err != nil {
			return nil, err
		}
		result = mutation
		revision = response.Object("HarnessRevision")
		data["RequestId"] = response.String("RequestId")
	}
	data["HarnessRevision"] = revision
	result.Data = data
	if !resourcewait.Requested(req) {
		result.Text = func(w io.Writer) {
			harnesscli.RenderRevision(w, revision)
			env.Next("agr harness revision get %s %d   # until PUBLISHED or PUBLISH_FAILED", harnessID, revisionNumber)
		}
		return result, nil
	}
	final, err := resourcewait.WaitForHarnessRevisionPublish(ctx, harnessID, revisionNumber, env.Client.RevisionGetter(harnessID, revisionNumber), resourcewait.OptionsFromDeps(env.Deps))
	if err != nil {
		return nil, err
	}
	data["HarnessRevision"] = final
	result.Text = func(w io.Writer) {
		harnesscli.RenderRevision(w, apivalue.Object(final))
		env.Next("agr harness endpoint %s --check   # new instances use this revision", harnessID)
	}
	return result, nil
}
