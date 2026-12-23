package instance

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	toolcode "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/code"
	sdkcommand "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/command"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/filesystem"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type handlerPlane struct {
	sandbox.Commands
	sandbox.Files
	reject bool
}

func (p handlerPlane) Run(_ context.Context, _ string, _ *sdkcommand.ProcessConfig, _ *sdkcommand.OnOutputConfig) (*sdkcommand.Result, error) {
	return &sdkcommand.Result{Stdout: []byte("out"), Stderr: []byte("err"), ExitCode: 7}, nil
}

func (p handlerPlane) RunCode(_ context.Context, _ string, _ *toolcode.RunCodeConfig, _ *toolcode.OnOutputConfig) (*toolcode.Execution, error) {
	return &toolcode.Execution{Logs: toolcode.Logs{Stdout: []string{"out"}, Stderr: []string{"err"}}, Error: &toolcode.ExecutionError{Value: "failed"}}, nil
}

func (p handlerPlane) Write(_ context.Context, path string, r io.Reader, _ *filesystem.WriteConfig) (*filesystem.WriteInfo, error) {
	if _, err := io.Copy(io.Discard, r); err != nil {
		return nil, err
	}
	if p.reject {
		return nil, errors.New("remote rejected upload after EOF")
	}
	return &filesystem.WriteInfo{Path: path}, nil
}

func (p handlerPlane) Read(context.Context, string, *filesystem.ReadConfig) (io.Reader, error) {
	return strings.NewReader("abc"), nil
}

func handlerDeps(p handlerPlane) command.Deps {
	return command.Deps{
		Config: &config.Config{Region: "ap-shanghai", Domain: "example.com", Auth: config.AuthConfig{SecretID: "test-id", SecretKey: "test-key"}},
		IO:     testIO(), Stdin: strings.NewReader(""),
		Sandbox: func(context.Context, string) (*sandbox.Clients, error) {
			return &sandbox.Clients{Commands: p, Code: p, Files: p}, nil
		},
		OverlayCreate: func(context.Context, string, string) (string, error) { return "ins-test", nil },
		OverlayDelete: func(context.Context, string) error { return errors.New("cleanup failed") },
	}
}

func TestExecutionFailurePreservesOutputAndCleanupWarning(t *testing.T) {
	for _, def := range []command.Def{execDef(), codeRunDef()} {
		t.Run(def.Spec.ID, func(t *testing.T) {
			deps := handlerDeps(handlerPlane{})
			rt, err := def.Build(deps)
			if err != nil {
				t.Fatal(err)
			}
			req := command.Request{Flags: map[string]command.FlagValue{"create-temp-instance": {Bool: true}, "tool-id": {String: "sdt-test"}}}
			if def.Spec.ID == "instance.exec" {
				req.Args = []string{"false"}
			} else {
				req.Flags["language"] = command.FlagValue{String: "python"}
				req.Flags["code"] = command.FlagValue{String: "raise Exception()"}
			}
			result, err := rt.Handler.Run(t.Context(), req)
			if err != nil || result == nil || result.Failure == nil || len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "cleanup failed") {
				t.Fatalf("result=%+v err=%v", result, err)
			}

			switch data := result.Data.(type) {
			case *output.ExecData:
				if result.ExitCode != 7 || result.Failure.Code != "REMOTE_COMMAND_FAILED" || data.Stdout != "out" || data.Stderr != "err" {
					t.Fatalf("exec: %+v", result)
				}
			case *output.CodeRunData:
				if result.ExitCode != output.ExitRemoteExecFailed || result.Failure.Code != "REMOTE_CODE_FAILED" || data.Stdout != "out" || data.Stderr != "err" || data.Error == nil {
					t.Fatalf("code: %+v", result)
				}
			default:
				t.Fatalf("unexpected result %T", data)
			}
		})
	}
}

func TestTransferResults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, reject := range []bool{true, false} {
		deps := handlerDeps(handlerPlane{reject: reject})
		_, err := runUpload(t.Context(), command.Request{Args: []string{"ins-test", path, "/dst"}}, deps)
		if (err != nil) != reject {
			t.Fatalf("reject=%t err=%v", reject, err)
		}
	}
	for _, target := range []string{path, "-"} {
		deps := handlerDeps(handlerPlane{})
		_, err := runDownload(t.Context(), command.Request{Args: []string{"ins-test", "/src", target}}, deps)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestExplicitEmptyStdin(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "parent")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString("parent"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old })
	for _, fromRequest := range []bool{false, true} {
		deps := handlerDeps(handlerPlane{})
		upload := &fakeFileUploadFileDataPlane{uploadBody: "unread"}
		deps.Sandbox = upload.connect
		req := command.Request{Args: []string{"ins-test", "-", "/dst"}}
		if fromRequest {
			req.Stdin = strings.NewReader("")
			deps.Stdin = f
		}
		if _, err := resolvePreflightCodeInput(req, deps, codeOptions{}); err == nil || output.ClassifyError(err).Failure.Code != "MISSING_CODE" {
			t.Fatalf("code: %v", err)
		}
		if _, err := runUpload(t.Context(), req, deps); err != nil || upload.uploadBody != "" {
			t.Fatalf("upload=%q err=%v", upload.uploadBody, err)
		}
	}
	if pos, err := f.Seek(0, io.SeekCurrent); err != nil || pos != 0 {
		t.Fatal("read process stdin")
	}
}

func TestBatchedListUsesSnapshotRegion(t *testing.T) {
	ids := make([]string, allPageLimit+1)
	for i := range ids {
		ids[i] = testInstanceID(i)
	}
	first, _ := instancePage(0, allPageLimit, allPageLimit, 0)(t.Context())
	last, _ := instancePage(allPageLimit, 1, 1, 0)(t.Context())
	deps := handlerDeps(handlerPlane{})
	deps.ControlPlane = &fakeListMixedControlPlane{responses: []any{first, last}}
	flags := instanceAllFlags()
	flags["instance-ids"] = command.FlagValue{Type: command.FlagStringArray, Strings: ids, Changed: true}
	result, err := runInstanceList(t, deps, flags)
	if err != nil {
		t.Fatal(err)
	}
	if result.Data.(map[string]any)["Items"].([]map[string]any)[0]["Region"] != deps.Config.Region {
		t.Fatal("lost snapshot region")
	}
}

func TestHandlerStdinIsolation(t *testing.T) {
	setupConfig(t)
	parent, err := os.CreateTemp(t.TempDir(), "parent")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = parent
	t.Cleanup(func() { os.Stdin = old; _ = parent.Close() })
	if _, err := parent.WriteString("process input"); err != nil {
		t.Fatal(err)
	}
	for _, def := range []command.Def{codeRunDef(), fileUploadDef()} {
		for _, source := range []string{"none", "request", "deps"} {
			t.Run(def.Spec.ID+"/"+source, func(t *testing.T) {
				if _, err := parent.Seek(0, io.SeekStart); err != nil {
					t.Fatal(err)
				}
				code, upload := &fakeCodeDataPlane{}, &fakeFileUploadFileDataPlane{}
				deps := command.Deps{Sandbox: code.connect}
				req := command.Request{Args: []string{"ins-test"}, Flags: map[string]command.FlagValue{"language": {String: "python"}}}
				wantError := "MISSING_CODE"
				if def.Spec.ID == "instance.file.upload" {
					deps.Sandbox = upload.connect
					req.Args = append(req.Args, "-", "/dst")
					wantError = "INVALID_LOCAL_PATH"
				}
				switch source {
				case "request":
					req.Stdin = strings.NewReader("piped")
				case "deps":
					deps.Stdin = strings.NewReader("piped")
				}
				rt, err := def.Build(deps)
				if err != nil {
					t.Fatal(err)
				}
				_, err = rt.Handler.Run(t.Context(), req)
				if pos, seekErr := parent.Seek(0, io.SeekCurrent); seekErr != nil || pos != 0 {
					t.Fatal("read process stdin")
				}
				if source == "none" {
					if err == nil || output.ClassifyError(err).Failure.Code != wantError {
						t.Fatalf("expected %s, got %v", wantError, err)
					}
				} else if err != nil || code.gotCode+upload.uploadBody != "piped" {
					t.Fatalf("code=%q upload=%q error=%v", code.gotCode, upload.uploadBody, err)
				}
			})
		}
	}
}

// Functions implement a reader without supporting interface equality.
type codeReaderFunc func([]byte) (int, error)

func (f codeReaderFunc) Read(buf []byte) (int, error) { return f(buf) }

func TestCodeInputUsesOnlyItsOwnTTY(t *testing.T) {
	for _, source := range []string{"request", "deps", "non-comparable", "tty"} {
		t.Run(source, func(t *testing.T) {
			streams, _, _, _ := iostreams.Test()
			streams.SetStdinTTY(true)
			streams.In = io.LimitReader(strings.NewReader("terminal"), 8)
			d := command.Deps{IO: streams}
			req := command.Request{}
			reader := io.LimitReader(strings.NewReader("print(1)"), 8)
			switch source {
			case "request":
				req.Stdin = reader
			case "deps":
				d.Stdin = reader
			case "non-comparable":
				streams.In = codeReaderFunc(streams.In.Read)
				req.Stdin = codeReaderFunc(reader.Read)
			}
			code, err := resolvePreflightCodeInput(req, d, codeOptions{})
			if source == "tty" {
				if err == nil || output.ClassifyError(err).Failure.Code != "MISSING_CODE" {
					t.Fatalf("read terminal: %q, %v", code, err)
				}
				return
			}
			if err != nil || code != "print(1)" {
				t.Fatalf("explicit code input: %q, %v", code, err)
			}
		})
	}
}
