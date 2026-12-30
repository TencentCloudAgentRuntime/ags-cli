package instance

import (
	"context"
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestLoginLogsIntoRunningInstance(t *testing.T) {
	setupConfig(t)
	status := "RUNNING"
	authMode := "TOKEN"
	cp := &fakeLoginControlPlane{instance: apivalue.Object{"Status": status, "AuthMode": authMode}}
	session := &fakeSession{}
	runtime, err := LoginWithRuntime(LoginDeps{
		RequireTTY:  func() error { return nil },
		Interactive: func() bool { return true },
		GetToken:    func(context.Context, string) (string, error) { return "token", nil },
		NewSession: func(accessToken, domain string) Session {
			session.token, session.domain = accessToken, domain
			return session
		},
	}).Build(command.Deps{
		Config:    routingSnapshot(),
		Instances: cp,
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-1"},
		ArgValues: map[string]string{"instance-id": "ins-1"},
		Flags:     map[string]command.FlagValue{"user": {Name: "user", Type: command.FlagString, String: "root"}},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if !result.StreamDone || cp.instanceID != "ins-1" || session.instanceID != "ins-1" || session.user != "root" || session.token != "token" || session.domain != "ap-shanghai.snapshot.example.com" {
		t.Fatalf("result=%#v cp=%#v session=%#v", result, cp, session)
	}
}

func TestLoginSkipsTokenForAuthNone(t *testing.T) {
	setupConfig(t)
	status := "RUNNING"
	authMode := "NONE"
	tokenCalls := 0
	runtime, err := LoginWithRuntime(LoginDeps{
		RequireTTY:  func() error { return nil },
		Interactive: func() bool { return true },
		GetToken: func(context.Context, string) (string, error) {
			tokenCalls++
			return "token", nil
		},
		NewSession: func(string, string) Session { return &fakeSession{} },
	}).Build(command.Deps{
		Instances: &fakeLoginControlPlane{instance: apivalue.Object{"Status": status, "AuthMode": authMode}},
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Args: []string{"ins-1"}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if tokenCalls != 0 {
		t.Fatalf("tokenCalls=%d, want 0", tokenCalls)
	}
}

func TestLoginRejectsStoppedInstance(t *testing.T) {
	setupConfig(t)
	status := "STOPPED"
	runtime, err := LoginWithRuntime(LoginDeps{
		RequireTTY:  func() error { return nil },
		Interactive: func() bool { return true },
		NewSession:  func(string, string) Session { return &fakeSession{} },
	}).Build(command.Deps{
		Instances: &fakeLoginControlPlane{instance: apivalue.Object{"Status": status}},
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Args: []string{"ins-1"}})
	if err == nil || !strings.Contains(err.Error(), "is stopped") {
		t.Fatalf("error=%v, want stopped error", err)
	}
}

func TestLoginClassifiesDataPlaneConnectError(t *testing.T) {
	setupConfig(t)
	status := "RUNNING"
	authMode := "TOKEN"
	runtime, err := LoginWithRuntime(LoginDeps{
		RequireTTY:  func() error { return nil },
		Interactive: func() bool { return true },
		GetToken:    func(context.Context, string) (string, error) { return "token", nil },
		NewSession: func(string, string) Session {
			return &fakeSession{err: connect.NewError(connect.CodeInternal, errors.New("envd closed PTY stream"))}
		},
	}).Build(command.Deps{
		Instances: &fakeLoginControlPlane{instance: apivalue.Object{"Status": status, "AuthMode": authMode}},
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Args: []string{"ins-1"}})
	cliErr, ok := err.(*output.CLIError)
	if !ok {
		t.Fatalf("error=%T %v, want CLIError", err, err)
	}
	if cliErr.Failure.Code != "DATA_PLANE_SESSION_ERROR" || cliErr.Failure.Details["ConnectCode"] != "INTERNAL" ||
		!strings.Contains(cliErr.Failure.Message, "envd closed PTY stream") ||
		!strings.Contains(cliErr.Failure.Hint, "envd data-plane") {
		t.Fatalf("failure=%#v", cliErr.Failure)
	}
}

func TestLoginClassifiesNonZeroPTYExit(t *testing.T) {
	setupConfig(t)
	status := "RUNNING"
	authMode := "TOKEN"
	runtime, err := LoginWithRuntime(LoginDeps{
		RequireTTY:  func() error { return nil },
		Interactive: func() bool { return true },
		GetToken:    func(context.Context, string) (string, error) { return "token", nil },
		NewSession: func(string, string) Session {
			return &fakeSession{exitCode: 130}
		},
	}).Build(command.Deps{
		Instances: &fakeLoginControlPlane{instance: apivalue.Object{"Status": status, "AuthMode": authMode}},
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Args: []string{"ins-1"}})
	if err != nil {
		t.Fatalf("Run returned error: %v, want nil", err)
	}
	if result == nil || !result.StreamDone || result.ExitCode != 130 {
		t.Fatalf("result=%#v, want StreamDone with ExitCode=130", result)
	}
}

func TestLoginPropagatesCleanExit(t *testing.T) {
	setupConfig(t)
	status := "RUNNING"
	authMode := "TOKEN"
	runtime, err := LoginWithRuntime(LoginDeps{
		RequireTTY:  func() error { return nil },
		Interactive: func() bool { return true },
		GetToken:    func(context.Context, string) (string, error) { return "token", nil },
		NewSession:  func(string, string) Session { return &fakeSession{} },
	}).Build(command.Deps{
		Instances: &fakeLoginControlPlane{instance: apivalue.Object{"Status": status, "AuthMode": authMode}},
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Args: []string{"ins-1"}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if result == nil || !result.StreamDone || result.ExitCode != 0 {
		t.Fatalf("result=%#v, want StreamDone with ExitCode=0", result)
	}
}

func TestLoginRequiresControlPlane(t *testing.T) {
	_, err := loginDef().Build(command.Deps{})
	if err == nil || !strings.Contains(err.Error(), "command.Deps.Instances") {
		t.Fatalf("error=%v, want missing control plane", err)
	}
}

func TestLoginNonInteractiveIsUsage(t *testing.T) {
	runtime, err := LoginWithRuntime(LoginDeps{RequireTTY: func() error { return nil }, Interactive: func() bool { return false }}).Build(command.Deps{
		Instances: &fakeLoginControlPlane{},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Handler.Run(t.Context(), command.Request{Args: []string{"ins-test"}})
	var classified *output.CLIError
	if !errors.As(err, &classified) || classified.Failure.Code != "TTY_REQUIRED" || classified.ExitCode != 2 {
		t.Fatalf("error=%v", err)
	}
}

func TestSessionClassificationRetainsCause(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, connect.NewError(connect.CodeInternal, errors.New("stream closed"))} {
		if got := classifySessionError(cause); !errors.Is(got, cause) {
			t.Fatalf("lost cause %v", cause)
		}
	}
	cause := connect.NewError(connect.CodeInternal, errors.New("stream closed"))
	original := output.NewCLIError(&output.Failure{Code: "CUSTOM", Kind: output.KindConflict, Message: "public failure", Hint: "hint"}).WithCause(cause)
	got := classifySessionError(original).(*output.CLIError)
	if got.Failure.Code != "CUSTOM" || !errors.Is(got, cause) {
		t.Fatal("existing classification overwritten")
	}
}

type fakeLoginControlPlane struct {
	instanceID string
	instance   apivalue.Object
}

func (f *fakeLoginControlPlane) GetInstance(_ context.Context, instanceID string) (apivalue.Object, error) {
	f.instanceID = instanceID
	return f.instance, nil
}

type fakeSession struct {
	token      string
	domain     string
	instanceID string
	user       string
	exitCode   int
	err        error
}

func (f *fakeSession) Connect(_ context.Context, instanceID, user, shell string) (int, error) {
	f.instanceID = instanceID
	f.user = user
	return f.exitCode, f.err
}
