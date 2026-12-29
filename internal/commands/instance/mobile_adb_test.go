package instance

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/tunnelstore"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestMobileADBDescriptor(t *testing.T) {
	module := mobileADBDef()
	spec := module.Spec
	if spec.ID != "instance.mobile.adb" || !spec.SupportsJSON {
		t.Fatalf("spec = %#v", spec)
	}
	if !spec.LocalOnly || !slices.Equal(spec.Output.Effects, []string{"update:instance"}) || len(spec.Output.ConditionalEffects) != 0 {
		t.Fatalf("ADB must use the local tunnel and declare its instance update: %+v", spec)
	}
	if spec.Args[0].Name != "instance-id" || !spec.Args[0].Required {
		t.Fatalf("args = %#v", spec.Args)
	}
	if spec.Args[1].Name != "adb-args" || !spec.Args[1].Required || !spec.Args[1].Repeatable || !spec.Args[1].AfterDash {
		t.Fatalf("args = %#v", spec.Args)
	}
}

func TestRunADBRequiresSeparator(t *testing.T) {
	_, err := buildMobileADBRuntime(t, command.Globals{}, &fakeMobileADBStore{}).Handler.Run(context.Background(), command.Request{Args: []string{"ins-1"}, DashPos: -1})
	if err == nil || !strings.Contains(err.Error(), "Use '--'") {
		t.Fatalf("error = %v, want separator usage", err)
	}
}

func TestRunADBStreamsCommand(t *testing.T) {
	store := &fakeMobileADBStore{entries: map[string]tunnelstore.TunnelEntry{"ins-1": {Port: 5555}}}
	runtime := buildMobileADBRuntime(t, command.Globals{}, store)
	result, err := runtime.Handler.Run(context.Background(), command.Request{Args: []string{"ins-1", "shell", "pwd"}, DashPos: 1})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if !result.StreamDone || result.ExitCode != 7 || result.Failure == nil || result.Failure.Kind != output.KindRemoteExecFailed {
		t.Fatalf("result = %#v", result)
	}
	if got := strings.Join(store.streamingArgs, " "); got != "-s 127.0.0.1:5555 shell pwd" {
		t.Fatalf("adb args = %q", got)
	}
}

func TestRunADBReturnsBufferedJSONResult(t *testing.T) {
	store := &fakeMobileADBStore{entries: map[string]tunnelstore.TunnelEntry{"ins-1": {Port: 5555}}}
	runtime := buildMobileADBRuntime(t, command.Globals{Output: "json", IsJSON: true}, store)
	result, err := runtime.Handler.Run(context.Background(), command.Request{Args: []string{"ins-1", "shell", "false"}, DashPos: 1})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	data := result.Data.(map[string]any)
	if result.ExitCode != 9 || result.Failure == nil || result.Failure.Kind != output.KindRemoteExecFailed ||
		data["Stdout"] != "out" || data["Stderr"] != "err" {
		t.Fatalf("result = %#v", result)
	}
}

func TestRunADBReturnsNoActiveTunnel(t *testing.T) {
	_, err := buildMobileADBRuntime(t, command.Globals{}, &fakeMobileADBStore{entries: map[string]tunnelstore.TunnelEntry{}}).Handler.Run(context.Background(), command.Request{Args: []string{"ins-1", "shell"}, DashPos: 1})
	if err == nil || !strings.Contains(err.Error(), "no active tunnel") {
		t.Fatalf("error = %v, want no active tunnel", err)
	}
}

func buildMobileADBRuntime(t *testing.T, globals command.Globals, store *fakeMobileADBStore) command.Runtime {
	t.Helper()
	runtime, err := mobileADBWithRuntime(mobileADBDeps{
		NewStore:        func() (mobileADBStore, error) { return store, nil },
		RequireADB:      func() (string, error) { return "/adb", nil },
		RunADBBuffered:  store.runBuffered,
		RunADBStreaming: store.runStreaming,
	}).Build(command.Deps{
		Globals: globals, IO: &iostreams.IOStreams{In: &bytes.Buffer{}, Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}},
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	return runtime
}

type fakeMobileADBStore struct {
	entries       map[string]tunnelstore.TunnelEntry
	streamingArgs []string
	bufferedArgs  []string
}

func (f *fakeMobileADBStore) Get(id string) (tunnelstore.TunnelEntry, bool, error) {
	entry, ok := f.entries[id]
	return entry, ok, nil
}

func (f *fakeMobileADBStore) runBuffered(_ context.Context, _ string, args ...string) (string, string, int, error) {
	f.bufferedArgs = append([]string(nil), args...)
	return "out", "err", 9, nil
}

func (f *fakeMobileADBStore) runStreaming(_ context.Context, _ string, args []string, _ io.Reader, _ io.Writer, _ io.Writer) (int, error) {
	f.streamingArgs = append([]string(nil), args...)
	return 7, nil
}
