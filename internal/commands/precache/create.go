package precache

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

func createDef() command.Def {
	api := apicli.BindingFor("pre-cache-image-task.create")
	spec := api.CommandSpec()
	spec.Output.Effects = []string{"create:pre-cache-image-task"}
	spec.RequestPropertyEnums = map[string][]string{"ImageRegistryType": {"enterprise", "personal", "custom"}}
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		apiReq, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		result, err := call.Executor.Execute(ctx, apiReq)
		if err != nil {
			return nil, err
		}
		result.Text = func(w io.Writer) { fmt.Fprintln(w, "OK") }
		return result, nil
	})
}
