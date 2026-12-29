package instance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdschema"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/tunnelstore"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
)

func TestMobileListConnections(t *testing.T) {
	created := time.Date(2026, 5, 21, 10, 0, 0, 0, time.UTC)
	ios, _, stdout, _ := iostreams.Test()
	runtime, err := mobileListWithRuntime(mobileStoreDeps{NewStore: func() (mobileStore, error) {
		return &fakeMobileStore{entries: map[string]tunnelstore.TunnelEntry{"ins-1": {PID: 123, Port: 5555, CreatedAt: created}}}, nil
	}}).Build(command.Deps{
		IO: ios,
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	data := result.Data.(map[string]any)
	if data["Total"] != 1 {
		t.Fatalf("data=%#v", data)
	}
	result.Text(stdout)
	if !strings.Contains(stdout.String(), "ins-1") || !strings.Contains(stdout.String(), "127.0.0.1:5555") {
		t.Fatalf("stdout=%q", stdout.String())
	}
}

func TestMobileListRendersEmptyConnections(t *testing.T) {
	ios, _, _, stderr := iostreams.Test()
	runtime, err := mobileListWithRuntime(mobileStoreDeps{NewStore: func() (mobileStore, error) {
		return &fakeMobileStore{entries: map[string]tunnelstore.TunnelEntry{}}, nil
	}}).Build(command.Deps{
		IO: ios,
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	result.Text(ioDiscard{})
	if !strings.Contains(stderr.String(), "No active connections") {
		t.Fatalf("stderr=%q", stderr.String())
	}
}

func TestMobileListHandlesCorruptStoreRecovery(t *testing.T) {
	ios, _, _, stderr := iostreams.Test()
	recovered := &tunnelstore.CorruptStoreRecoveredError{Path: "bad", BackupPath: "backup"}
	runtime, err := mobileListWithRuntime(mobileStoreDeps{NewStore: func() (mobileStore, error) {
		return &fakeMobileStore{err: recovered}, nil
	}}).Build(command.Deps{
		IO: ios,
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if len(result.Warnings) != 1 {
		t.Fatalf("warnings=%#v", result.Warnings)
	}
	result.Text(ioDiscard{})
	if !strings.Contains(stderr.String(), "Warning:") {
		t.Fatalf("stderr=%q", stderr.String())
	}
}

func TestMobileListReturnsListError(t *testing.T) {
	runtime, err := mobileListWithRuntime(mobileStoreDeps{NewStore: func() (mobileStore, error) {
		return &fakeMobileStore{err: errors.New("boom")}, nil
	}}).Build(command.Deps{
		IO: testIO(),
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{})
	if err == nil || !strings.Contains(err.Error(), "failed to list tunnels") {
		t.Fatalf("error=%v, want list error", err)
	}
}

func TestMobileListPruneEffects(t *testing.T) {
	d := mobileListDef()
	s := cmdschema.FromDef(d)
	if !d.Spec.LocalOnly || !slices.Equal(d.Spec.Output.ConditionalEffects, []string{"delete:tunnel"}) ||
		!s.Mutation || s.RequiresAuth || s.CreatesResource || s.ConditionalCreatesResource {
		t.Fatalf("unexpected mobile list effects: %+v schema=%+v", d.Spec.Output, s)
	}
}
