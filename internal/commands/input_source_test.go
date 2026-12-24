package commands_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

// Bypass the MCP adapter to exercise the readers themselves, including
// workflows that have not been enabled as MCP tools.
func TestInlineOnlyReaders(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		reg, err := commands.Registry()
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), "sentinel")
		if err := os.WriteFile(file, []byte("[]"), 0600); err != nil {
			t.Fatal(err)
		}
		opts := invocation.Options{InputSource: request.InlineOnly, WatchSignals: context.WithCancel,
			Config:  &config.Config{Auth: config.AuthConfig{SecretID: "mock-id", SecretKey: "mock-key"}},
			Globals: command.Globals{NonInteractive: true, IsJSON: true},
			Override: func(d *command.Deps) {
				if d.RawAPI != nil {
					d.RawAPI = nil // api.call otherwise uses its own live client.
					return
				}
				d.ControlPlane.(*controlplane.SDK).RawSender = func(context.Context, string, string, []byte) ([]byte, error) {
					t.Error("unexpected cloud request")
					return nil, errors.New("unexpected request")
				}
			}}
		check := func(id string, err error) {
			t.Helper()
			if err == nil || output.ClassifyError(err).Failure.Code != "INVALID_REQUEST_INPUT" || output.ClassifyError(err).Failure.Message != "local files and stdin are disabled" {
				t.Errorf("%s expected inline policy rejection, got %v", id, err)
			}
		}
		run := func(id string, args []string, flags map[string]any) {
			t.Helper()
			def, ok := reg.Lookup(id)
			if !ok {
				t.Fatalf("missing %s", id)
			}
			req, err := cmdtree.BuildRequestFrom(def.Spec, args, nil, -1, flags)
			if err != nil {
				t.Fatalf("%s request: %v", id, err)
			}
			_, err = invocation.Execute(t.Context(), def, opts, func() (command.Request, error) { return req, nil })
			check(id, err)
		}
		for _, v := range []string{"@" + file, "-"} {
			run("api.call", []string{"DescribeSandboxInstanceList"}, map[string]any{"request": v})
			run("credential.provider.create", nil, map[string]any{"name": "example", "type": "OAuth2", "provider-config": v})
			run("credential.provider.update", []string{"p"}, map[string]any{"provider-config": v})
			run("credential.oauth2.acquire", nil, map[string]any{"credential-provider-id": "p", "workload-identity-token": "mock", "flow": "AUTHORIZATION_CODE", "custom-parameters": v})
			run("instance.list", nil, map[string]any{"request": v})
			run("instance.list", nil, map[string]any{"filters": v})
			run("instance.debug", nil, map[string]any{"tool-id": "sdt-1", "metadata": v})
			run("credential.secret.set", nil, map[string]any{"scope": "read", "user-id": "u", "credential-provider-id": "p", "secret": "test", "metadata": v})
			req := command.Request{InputSource: request.InlineOnly, Flags: map[string]command.FlagValue{"value": {Changed: true, String: v}}}
			check("JSONFlag", harnesscli.JSONFlag(req, "value", new(any)))
			if v != "-" {
				_, err := harnesscli.TextFlag(req, "value")
				check("TextFlag", err)
			}
		}
		run("instance.file.upload", []string{"ins-1", file, "/remote"}, nil)
		run("instance.file.download", []string{"ins-1", "/remote", file}, nil)
		run("instance.code.run", []string{"ins-1"}, map[string]any{"file": []string{file}})
		run("instance.code.run", []string{"ins-1"}, nil)
		run("credential.secret.set", nil, map[string]any{"scope": "read", "user-id": "u", "credential-provider-id": "p", "from-stdin": true})
		if apimeta.ActiveChannel() == apimeta.Preview {
			run("harness.prompt", []string{"h-1", "-"}, nil)
		}
	})
}
