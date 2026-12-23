package instance

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/token"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil/cloudmock"
)

func TestBrowserVNCBuildsBrowserURLs(t *testing.T) {
	setupVNCConfig(t)
	ios, _, stdout, _ := iostreams.Test()
	runtime, err := browserVNCWithRuntime(browserVNCDeps{
		AcquireToken: func(context.Context, string) (string, error) { return "token", nil },
	}).Build(command.Deps{
		IO: ios,
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-1"},
		ArgValues: map[string]string{"instance-id": "ins-1"},
		Flags:     map[string]command.FlagValue{"port": {Name: "port", Type: command.FlagInt, Int: 9000}},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	data := result.Data.(map[string]any)
	if data["InstanceId"] != "ins-1" || !strings.Contains(data["VncUrl"].(string), "access_token=token") {
		t.Fatalf("data=%#v", data)
	}
	result.Text(stdout)
	if !strings.Contains(stdout.String(), "VNC URL:") || !strings.Contains(stdout.String(), "CDP URL:") {
		t.Fatalf("stdout=%q", stdout.String())
	}
}

func TestBrowserVNCRejectsInvalidPort(t *testing.T) {
	setupVNCConfig(t)
	runtime, err := browserVNCDef().Build(command.Deps{IO: testIO()})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-1"},
		ArgValues: map[string]string{"instance-id": "ins-1"},
		Flags:     map[string]command.FlagValue{"port": {Name: "port", Type: command.FlagInt, Int: 70000}},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid port") {
		t.Fatalf("error=%v, want invalid port", err)
	}
}

func TestBuildURLs(t *testing.T) {
	vncURL := buildVNCURL("ins-1", "ap-guangzhou", "example.com", "token", 9000)
	if !strings.Contains(vncURL, "9000-ins-1.ap-guangzhou.example.com") || !strings.Contains(vncURL, "access_token=token") {
		t.Fatalf("vncURL=%q", vncURL)
	}
	cdpURL := buildCDPURL("ins-1", "ap-guangzhou", "example.com", "token", 9000)
	if !strings.Contains(cdpURL, "/cdp?access_token=token") {
		t.Fatalf("cdpURL=%q", cdpURL)
	}
}

func setupVNCConfig(t *testing.T) {
	t.Helper()
	if err := config.Init(); err != nil {
		t.Fatalf("config.Init: %v", err)
	}
	config.SetSecretID("AKIDfake")
	config.SetSecretKey("fakeSecretKey")
	config.SetRegion("ap-guangzhou")
	config.SetDomain("example.com")
}

func testIO() *iostreams.IOStreams {
	return &iostreams.IOStreams{In: &bytes.Buffer{}, Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}}
}

func TestBrowserVNCRejectsInvalidToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	setupVNCConfig(t)
	cloudmock.Install(t, func(action string, _ map[string]any) (map[string]any, error) {
		if action != "AcquireSandboxInstanceToken" {
			t.Fatalf("unexpected %s", action)
		}
		return map[string]any{"Token": map[string]any{}}, nil
	})
	rt, err := browserVNCDef().Build(command.Deps{IO: testIO(), AcquireInstanceToken: sandbox.AcquireInstanceToken})
	if err != nil {
		t.Fatal(err)
	}
	result, err := rt.Handler.Run(t.Context(), command.Request{Args: []string{"ins-test"}})
	if result != nil || err == nil || !strings.Contains(err.Error(), "Token") {
		t.Fatalf("result=%v err=%v", result, err)
	}
}

func routingSnapshot() *config.Config {
	return &config.Config{Region: "ap-shanghai", Domain: "snapshot.example.com", Auth: config.AuthConfig{SecretID: "snapshot-id", SecretKey: "snapshot-key"}}
}

func TestBrowserVNCInvocationUsesSnapshot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	setupVNCConfig(t)
	config.SetRegion("ap-beijing")
	config.SetDomain("process.example.com")
	cache, err := token.NewCache()
	if err != nil {
		t.Fatal(err)
	}
	const id = "ins-test"
	if err := cache.Set(id, "process-token"); err != nil {
		t.Fatal(err)
	}
	cloudmock.Install(t, func(action string, args map[string]any) (map[string]any, error) {
		if action != "AcquireSandboxInstanceToken" || args["InstanceId"] != id {
			t.Fatalf("unexpected request %s %v", action, args)
		}
		return map[string]any{"Token": "snapshot-token"}, nil
	})
	cfg := routingSnapshot()
	got := invocation.Run(t.Context(), browserVNCDef(), command.Request{Args: []string{id}}, invocation.Options{Config: cfg})
	if got.ExitCode != 0 {
		t.Fatalf("failure: %+v", got.Envelope.Failure)
	}
	data := got.Envelope.Data.(map[string]any)
	const base = "https://9000-ins-test.ap-shanghai.snapshot.example.com"
	if data["VncUrl"] != base+"/novnc/vnc_lite.html?&path=websockify?access_token=snapshot-token" || data["CdpUrl"] != base+"/cdp?access_token=snapshot-token" {
		t.Fatalf("mixed snapshot: %v", data)
	}
	if value, ok := cache.Get(id); !ok || value != "process-token" {
		t.Error("snapshot overwrote process cache")
	}
}
