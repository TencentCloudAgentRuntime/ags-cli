package commands

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
)

type confirmationPlane struct{ deletes int }

func (p *confirmationPlane) DeleteInstance(context.Context, string) error {
	p.deletes++
	return nil
}

func (p *confirmationPlane) DeleteTool(context.Context, string) error {
	p.deletes++
	return nil
}

func (p *confirmationPlane) bind(d *command.Deps) {
	d.InstanceDeletion, d.ToolDeletion, d.ControlPlane = p, p, p
}

func (p *confirmationPlane) Call(_ context.Context, action string, req map[string]any) (apivalue.Object, error) {
	if action == "DescribeHarness" {
		return apivalue.Object{"Harness": map[string]any{"HarnessId": req["HarnessId"]}}, nil
	}
	p.deletes++
	return apivalue.Object{"RequestId": "test"}, nil
}

func confirmationRequest(def command.Def) command.Request {
	return command.Request{Args: []string{"test-id"}, ArgValues: map[string]string{def.Spec.Args[0].Name: "test-id"}}
}

func deleteCancelled(data any) bool {
	fields, _ := data.(map[string]any)
	return fields["Cancelled"] == true
}

func TestInvocationDeleteConfirmation(t *testing.T) {
	apimeta.UseChannel(t, apimeta.Preview)
	for _, id := range []string{"instance.delete", "tool.delete", "instance.snapshot.delete", "harness.delete", "model-provider.delete"} {
		def := registeredDef(t, id)
		for _, tc := range []struct {
			name           string
			input, request io.Reader
			wantDeletes    int
		}{
			{"missing", nil, nil, 0},
			{"empty", strings.NewReader(""), nil, 0},
			{"decline", strings.NewReader("n\n"), nil, 0},
			{"confirm", strings.NewReader("y\n"), nil, 1},
			{"request-declines", strings.NewReader("y\n"), strings.NewReader("n\n"), 0},
		} {
			t.Run(id+"/"+tc.name, func(t *testing.T) {
				plane := &confirmationPlane{}
				ios, _, stdout, stderr := iostreams.Test()
				ios.SetStdinTTY(true)
				ios.In = tc.input
				req := confirmationRequest(def)
				req.Stdin = tc.request
				got := invocation.Run(t.Context(), def, req, invocation.Options{IO: ios, Override: plane.bind})
				if got.ExitCode != 0 || plane.deletes != tc.wantDeletes || deleteCancelled(got.Envelope.Data) != (tc.wantDeletes == 0) {
					t.Fatalf("deletes=%d envelope=%+v", plane.deletes, got.Envelope)
				}
				if stdout.Len() != 0 || !strings.Contains(stderr.String(), "Proceed? [y/N]") {
					t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
				}
			})
		}
	}
}

func TestDeleteWithoutInput(t *testing.T) {
	for _, id := range []string{"instance.delete", "tool.delete", "instance.snapshot.delete"} {
		t.Run(id, func(t *testing.T) {
			def := registeredDef(t, id)
			req := confirmationRequest(def)
			plane := &confirmationPlane{}
			var deps command.Deps
			plane.bind(&deps)

			cmd, err := cmdtree.BuildCommand(def, deps)
			if err != nil {
				t.Fatal(err)
			}
			var stdout strings.Builder
			cmd.SetOut(&stdout)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(req.Args)
			if err := cmd.ExecuteContext(t.Context()); err != nil || plane.deletes != 0 || !strings.Contains(stdout.String(), "Cancelled.") {
				t.Fatalf("tree: deletes=%d stdout=%q err=%v", plane.deletes, stdout.String(), err)
			}
			result, err := invocation.Execute(t.Context(), def, invocation.FromDeps(deps), func() (command.Request, error) { return req, nil })
			if err != nil || plane.deletes != 0 || result == nil || !deleteCancelled(result.Data) {
				t.Fatalf("execute: deletes=%d result=%+v err=%v", plane.deletes, result, err)
			}
			got := invocation.Run(t.Context(), def, req, invocation.Options{Override: plane.bind})
			if got.ExitCode != 0 || plane.deletes != 0 || !deleteCancelled(got.Envelope.Data) {
				t.Fatalf("run: deletes=%d envelope=%+v", plane.deletes, got.Envelope)
			}
		})
	}
}

func TestDeleteWithExplicitNonTTY(t *testing.T) {
	for _, id := range []string{"instance.delete", "tool.delete", "instance.snapshot.delete"} {
		t.Run(id, func(t *testing.T) {
			def := registeredDef(t, id)
			req := confirmationRequest(def)
			plane := &confirmationPlane{}
			ios, stdin, _, stderr := iostreams.Test()
			stdin.WriteString("n\n")
			got := invocation.Run(t.Context(), def, req, invocation.Options{IO: ios, Override: plane.bind})
			if got.ExitCode != 0 || plane.deletes != 1 || stdin.String() != "n\n" || stderr.Len() != 0 {
				t.Fatalf("deletes=%d envelope=%+v stdin=%q stderr=%q", plane.deletes, got.Envelope, stdin, stderr)
			}
		})
	}
}

func TestExecuteDeleteWithMissingStreams(t *testing.T) {
	ios := &iostreams.IOStreams{}
	ios.SetStdinTTY(true)
	plane := &confirmationPlane{}
	deps := command.Deps{IO: ios, InstanceDeletion: plane}
	result, err := invocation.Execute(t.Context(), registeredDef(t, "instance.delete"), invocation.FromDeps(deps), func() (command.Request, error) {
		return command.Request{Args: []string{"test-id"}}, nil
	})
	if err != nil || result == nil || !deleteCancelled(result.Data) || plane.deletes != 0 {
		t.Fatalf("deletes=%d result=%+v err=%v", plane.deletes, result, err)
	}
	if ios.Out != nil || ios.ErrOut != nil || ios.In != nil {
		t.Fatal("mutated caller streams")
	}
}
