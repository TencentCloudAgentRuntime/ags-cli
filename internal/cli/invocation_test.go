package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func TestInvocationMatchesRegistryJSON(t *testing.T) {
	testchannel.Isolated(t, func(t *testing.T) {
		registry, err := commands.Registry()
		if err != nil {
			t.Fatal(err)
		}
		if err := cli.AttachCommandRegistry(registry); err != nil {
			t.Fatal(err)
		}
		visible := 0
		for def := range registry.All() {
			if !def.Spec.Hidden {
				visible++
			}
		}
		checked, positives, expectedPositives := 0, 0, 0
		for _, schema := range cli.GetAllSchemasForTest() {
			wantHint := strings.Contains(schema.Idempotency, "client_token")
			if wantHint {
				expectedPositives++
			}
			def, ok := registry.Lookup(schema.Name)
			if !ok {
				continue
			}
			checked++
			failure := invocation.WithIdempotencyHint(def, &output.Failure{Retryable: true})
			gotHint := strings.Contains(failure.Hint, "--client-token")
			if gotHint {
				positives++
			}
			if gotHint != wantHint {
				t.Errorf("retry advice diverged from schema for %s", schema.Name)
			}
		}
		if checked != visible || checked == 0 || positives != expectedPositives || positives == 0 {
			t.Fatalf("checked %d of %d visible registry commands, %d of %d client-token cases", checked, visible, positives, expectedPositives)
		}
		def, ok := registry.Lookup("instance.list")
		if !ok {
			t.Fatal("missing instance.list")
		}
		for _, all := range []bool{true, false} {
			flag := "--all"
			if !all {
				flag = "--all=false"
			}
			proc := runSchemaCLI(t, "instance", "list", flag, "--request", "{}", "-o", "json")
			req := command.Request{Flags: map[string]command.FlagValue{
				"all":     {Name: "all", Type: command.FlagBool, Bool: all, Changed: true},
				"request": {Name: "request", Type: command.FlagString, String: "{}", Changed: true},
			}, ChangedFlags: map[string]bool{"request": true, "all": true}, RawRequest: []byte("{}")}
			got := invocation.Run(t.Context(), def, req, invocation.Options{Config: &config.Config{}, Globals: command.Globals{IsJSON: true, Output: "json"}})
			var cliEnv output.Envelope
			if err := json.Unmarshal(proc.stdout, &cliEnv); err != nil {
				t.Fatal(err)
			}
			cliEnv.Meta.DurationMs = got.Envelope.Meta.DurationMs
			if proc.exitCode != output.ExitUsage || proc.exitCode != got.ExitCode || cliEnv.Failure.Code != "REQUEST_FLAG_CONFLICT" || !reflect.DeepEqual(&cliEnv, got.Envelope) || len(proc.stderr) != 0 {
				t.Fatalf("CLI=%s invocation=%+v stderr=%q", proc.stdout, got.Envelope, proc.stderr)
			}
		}
	})
}

type partialInstanceDeleter struct{}

func (partialInstanceDeleter) DeleteInstance(_ context.Context, id string) error {
	if id == "ins-fail" {
		return errors.New("backend delete failed")
	}
	return nil
}

type partialToolDeleter struct{}

func (partialToolDeleter) DeleteTool(_ context.Context, id string) error {
	if id == "sdt-fail" {
		return errors.New("backend delete failed")
	}
	return nil
}

func TestInvocationBatchDeletePartialSuccess(t *testing.T) {
	testchannel.Isolated(t, testInvocationBatchDeletePartialSuccess)
}

func testInvocationBatchDeletePartialSuccess(t *testing.T) {
	registry, err := commands.Registry()
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.AttachCommandRegistry(registry); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id       string
		args     []string
		override func(*command.Deps)
	}{
		{
			id:   "instance.delete",
			args: []string{"ins-ok", "ins-fail"},
			override: func(d *command.Deps) {
				d.InstanceDeletion = partialInstanceDeleter{}
			},
		},
		{
			id:   "tool.delete",
			args: []string{"sdt-ok", "sdt-fail"},
			override: func(d *command.Deps) {
				d.ToolDeletion = partialToolDeleter{}
			},
		},
	} {
		t.Run(tc.id, func(t *testing.T) {
			def, ok := registry.Lookup(tc.id)
			if !ok {
				t.Fatalf("missing %s", tc.id)
			}
			req := command.Request{
				CommandID: tc.id,
				Args:      tc.args,
				Flags: map[string]command.FlagValue{
					"yes": {Name: "yes", Type: command.FlagBool, Bool: true, Changed: true},
				},
				ChangedFlags: map[string]bool{"yes": true},
			}
			got := invocation.Run(t.Context(), def, req, invocation.Options{
				Config:   &config.Config{Auth: config.AuthConfig{SecretID: "id", SecretKey: "key"}},
				Globals:  command.Globals{IsJSON: true, Output: "json", NonInteractive: true},
				Override: tc.override,
			})
			if got.ExitCode != output.ExitPartialSuccess {
				t.Fatalf("exitCode=%d want %d (env=%+v)", got.ExitCode, output.ExitPartialSuccess, got.Envelope)
			}
			if got.Envelope.Status != "partial" {
				t.Fatalf("status=%q want partial (failure=%+v)", got.Envelope.Status, got.Envelope.Failure)
			}
			if got.Envelope.Failure == nil || got.Envelope.Failure.Kind != output.KindPartialSuccess {
				t.Fatalf("failure=%+v want kind=%q", got.Envelope.Failure, output.KindPartialSuccess)
			}
		})
	}
}
