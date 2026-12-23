package cli

import (
	"context"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
)

func registryRuntimeDeps(commandID string) command.Deps {
	// The CLI owns process secrets, so it never borrows a request scope.
	deps, release := invocation.NewDeps(context.Background(), commandID, registryOptions())
	defer release()
	return deps
}

func TestRegistrySnapshotsEachInvocation(t *testing.T) {
	installRegistrySpinnerGlobals(t)
	previous := *config.Get()
	t.Cleanup(func() { *config.Get() = previous })
	var calls []command.Deps
	module := command.Def{
		Spec: command.Spec{ID: "probe", Path: []string{"probe"}, SupportsJSON: true, SupportsNDJSON: true},
		Build: func(deps command.Deps) (command.Runtime, error) {
			calls = append(calls, deps)
			return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) { return nil, nil })}, nil
		},
	}
	cmd, err := buildCLIRegistryCommand(module, command.Deps{})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Fatal("built runtime during registration")
	}
	for _, format := range []string{"json", "ndjson"} {
		outputFmt = format
		nonInteractive = format == "json"
		config.Get().Sandbox.DefaultUser = "user-" + format
		if err := cmd.RunE(cmd, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(calls) != 2 {
		t.Fatalf("got %d runtime builds, want 2", len(calls))
	}
	first, second := calls[0].Globals, calls[1].Globals
	if first.Output != "json" || !first.IsJSON || first.IsNDJSON || !first.NonInteractive ||
		second.Output != "ndjson" || second.IsJSON || !second.IsNDJSON || second.NonInteractive {
		t.Fatal("output or interaction mode leaked across executions")
	}
	if calls[0].Config.Sandbox.DefaultUser != "user-json" || calls[1].Config.Sandbox.DefaultUser != "user-ndjson" {
		t.Fatal("configuration was captured too early or shared across executions")
	}
	if calls[0].ControlPlane == nil || calls[0].RawAPI != nil || registryRuntimeDeps("api.call").RawAPI == nil {
		t.Fatal("wrong transport selected for command")
	}
}
