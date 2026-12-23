package instance

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/tunnelstore"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
)

func TestMobileConnectDescriptor(t *testing.T) {
	module := mobileConnectDef()
	spec := module.Spec
	if spec.ID != "instance.mobile.connect" || len(module.Groups) != 2 || !spec.SupportsJSON {
		t.Fatalf("descriptor = %#v", module)
	}
}

func TestNewTunnelCommandSessionToken(t *testing.T) {
	t.Setenv("TENCENTCLOUD_TOKEN", "process-session")
	withToken := routingSnapshot()
	withToken.Auth.Token = "snapshot-session"
	for _, tc := range []struct {
		name string
		deps command.Deps
		want []string
	}{
		{"global override", command.Deps{Config: withToken, Globals: command.Globals{Token: "flag-session"}}, []string{"flag-session"}},
		{"snapshot", command.Deps{Config: withToken}, []string{"snapshot-session"}},
		{"snapshot without token", command.Deps{Config: routingSnapshot()}, nil},
		{"legacy environment", command.Deps{}, []string{"process-session"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewTunnelCommand("agr", tc.deps, "ins-1", 0)
			var tokens []string
			for _, entry := range cmd.Env {
				if value, ok := strings.CutPrefix(entry, "TENCENTCLOUD_TOKEN="); ok {
					tokens = append(tokens, value)
				}
			}
			if !slices.Equal(tokens, tc.want) {
				t.Fatal("unexpected session credentials in daemon environment")
			}
			if strings.Contains(strings.Join(cmd.Args, " "), "-session") {
				t.Fatal("session token exposed on daemon command line")
			}
		})
	}
}

func TestRunConnectStartsTunnelAndSavesMapping(t *testing.T) {
	store := &fakeMobileConnectStore{}
	stderr := &bytes.Buffer{}
	result, err := buildMobileConnectRuntime(t, store, stderr, nil).Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-1"},
		ArgValues: map[string]string{"instance-id": "ins-1"},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	data := result.Data.(map[string]any)
	if data["AdbAddress"] != "127.0.0.1:5555" || store.savedID != "ins-1" || store.saved.Port != 5555 {
		t.Fatalf("result=%#v store=%#v", result, store)
	}
	result.Text(io.Discard)
	if !strings.Contains(stderr.String(), "connected to ins-1") || !strings.Contains(stderr.String(), "/tmp/tunnel.log") {
		t.Fatalf("stderr=%q", stderr.String())
	}
}

func TestRunConnectDisconnectsStaleTunnel(t *testing.T) {
	store := &fakeMobileConnectStore{entries: map[string]tunnelstore.TunnelEntry{"ins-1": {Port: 4444}}}
	_, err := buildMobileConnectRuntime(t, store, &bytes.Buffer{}, nil).Handler.Run(context.Background(), command.Request{Args: []string{"ins-1"}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if store.cleaned != "ins-1" || store.disconnected != "127.0.0.1:4444" {
		t.Fatalf("store=%#v", store)
	}
}

func TestRunConnectTreatsADBConnectFailureAsWarning(t *testing.T) {
	store := &fakeMobileConnectStore{}
	stderr := &bytes.Buffer{}
	result, err := buildMobileConnectRuntime(t, store, stderr, errors.New("adb refused")).Handler.Run(context.Background(), command.Request{Args: []string{"ins-1"}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	result.Text(io.Discard)
	if !strings.Contains(stderr.String(), "adb connect failed") {
		t.Fatalf("stderr=%q", stderr.String())
	}
}

func TestRunConnectRequiresADB(t *testing.T) {
	runtime, err := MobileConnectWithRuntime(MobileConnectDeps{
		RequireADB: func() (string, error) { return "", errors.New("missing adb") },
	}).Build(command.Deps{
		IO: connectTestIO(&bytes.Buffer{}),
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Args: []string{"ins-1"}})
	if err == nil || !strings.Contains(err.Error(), "missing adb") {
		t.Fatalf("error=%v, want adb error", err)
	}
}

func buildMobileConnectRuntime(t *testing.T, store *fakeMobileConnectStore, stderr *bytes.Buffer, adbConnectErr error) command.Runtime {
	t.Helper()
	runtime, err := MobileConnectWithRuntime(MobileConnectDeps{
		RequireADB:     func() (string, error) { return "/adb", nil },
		ValidateConfig: func() error { return nil },
		NewStore:       func() (MobileConnectStore, error) { return store, nil },
		DisconnectADB: func(_ string, addr string) error {
			store.disconnected = addr
			return nil
		},
		StartTunnel: func(_ context.Context, _ string, _ int) (TunnelReady, error) {
			return TunnelReady{Port: 5555, PID: 123, ExePath: "/agr", LogPath: "/tmp/tunnel.log"}, nil
		},
		ConnectADB: func(_ string, _ string, _ int, _ io.Writer) error {
			return adbConnectErr
		},
	}).Build(command.Deps{
		IO:  connectTestIO(stderr),
		Now: func() time.Time { return time.Unix(100, 0) },
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	return runtime
}

func connectTestIO(stderr *bytes.Buffer) *iostreams.IOStreams {
	return &iostreams.IOStreams{In: &bytes.Buffer{}, Out: &bytes.Buffer{}, ErrOut: stderr}
}

type fakeMobileConnectStore struct {
	entries      map[string]tunnelstore.TunnelEntry
	cleaned      string
	savedID      string
	saved        tunnelstore.TunnelEntry
	disconnected string
}

func (f *fakeMobileConnectStore) Get(id string) (tunnelstore.TunnelEntry, bool, error) {
	entry, ok := f.entries[id]
	return entry, ok, nil
}

func (f *fakeMobileConnectStore) Cleanup(id string) error {
	f.cleaned = id
	return nil
}

func (f *fakeMobileConnectStore) Save(id string, entry tunnelstore.TunnelEntry) error {
	f.savedID = id
	f.saved = entry
	return nil
}
