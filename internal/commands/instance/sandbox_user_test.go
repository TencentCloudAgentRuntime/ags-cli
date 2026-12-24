package instance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	sdkcommand "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/command"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/filesystem"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/pty"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

const fileUnknownUser = `401: {"code":401,"message":"error looking up user 'user': user: unknown user user"}`

type envdPlane struct {
	sandbox.Commands
	failures      []error
	users         []string
	shells        []string
	bodies        []string
	firstRead     int64
	partialOutput bool
	stdoutAt      int
}

func (p *envdPlane) attempt(user string) error {
	p.users = append(p.users, user)
	if len(p.users) <= len(p.failures) {
		return p.failures[len(p.users)-1]
	}
	return nil
}

func (p *envdPlane) Run(_ context.Context, _ string, cfg *sdkcommand.ProcessConfig, callbacks *sdkcommand.OnOutputConfig) (*sdkcommand.Result, error) {
	return p.run("bash", cfg, callbacks)
}

func (p *envdPlane) runSh(_ context.Context, _ string, cfg *sdkcommand.ProcessConfig, callbacks *sdkcommand.OnOutputConfig) (*sdkcommand.Result, error) {
	return p.run("sh", cfg, callbacks)
}

func (p *envdPlane) run(shell string, cfg *sdkcommand.ProcessConfig, callbacks *sdkcommand.OnOutputConfig) (*sdkcommand.Result, error) {
	p.shells = append(p.shells, shell)
	if p.stdoutAt == len(p.shells) {
		callbacks.OnStdout([]byte("partial"))
	}
	if p.partialOutput {
		callbacks.OnStderr([]byte("partial"))
	}
	if err := p.attempt(cfg.User); err != nil {
		return nil, err
	}
	if callbacks != nil {
		callbacks.OnStdout([]byte("done"))
	}
	return &sdkcommand.Result{Stdout: []byte("done")}, nil
}

func (p *envdPlane) Connect(_ context.Context, _, user, shell string) (int, error) {
	p.shells = append(p.shells, shell)
	return 0, p.attempt(user)
}

func (p *envdPlane) Read(_ context.Context, _ string, cfg *filesystem.ReadConfig) (io.Reader, error) {
	if err := p.attempt(cfg.User); err != nil {
		return nil, err
	}
	return strings.NewReader("downloaded"), nil
}

func (p *envdPlane) Write(_ context.Context, path string, r io.Reader, cfg *filesystem.WriteConfig) (*filesystem.WriteInfo, error) {
	if len(p.users) == 0 && p.firstRead > 0 {
		r = io.LimitReader(r, p.firstRead)
	}
	body, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	p.bodies = append(p.bodies, string(body))
	if err := p.attempt(cfg.User); err != nil {
		return nil, err
	}
	return &filesystem.WriteInfo{Path: path}, nil
}

func (p *envdPlane) deps() command.Deps {
	return command.Deps{
		Config:    routingSnapshot(),
		Instances: &fakeLoginControlPlane{instance: apivalue.Object{"Status": "RUNNING", "AuthMode": "NONE"}},
		Sandbox: func(context.Context, string) (*sandbox.Clients, error) {
			return &sandbox.Clients{Commands: p, RunSh: p.runSh, Files: p}, nil
		},
	}
}

func (p *envdPlane) login() command.Def {
	return LoginWithRuntime(LoginDeps{
		RequireTTY: func() error { return nil },
		NewSession: func(string, string) Session { return p },
	})
}

func TestSandboxUserFallback(t *testing.T) {
	missing := fmt.Errorf("start: %w", connect.NewError(connect.CodeUnauthenticated, errors.New("invalid username: 'user'")))
	for _, tc := range []struct {
		name       string
		flag       command.FlagValue
		configured string
		want       []string
	}{
		{"implicit", command.FlagValue{}, "", []string{"user", "root"}},
		{"explicit user", command.FlagValue{String: "user", Changed: true}, "", []string{"user"}},
		{"explicit root", command.FlagValue{String: "root", Changed: true}, "", []string{"root"}},
		{"explicit empty", command.FlagValue{Changed: true}, "", []string{"user"}},
		{"legacy configured user", command.FlagValue{}, "user", []string{"user", "root"}},
		{"explicit legacy user", command.FlagValue{String: "user", Changed: true}, "user", []string{"user"}},
		{"provided value", command.FlagValue{String: "user"}, "", []string{"user"}},
		{"configured name", command.FlagValue{}, "alice", []string{"alice"}},
		{"flag precedence", command.FlagValue{String: "user", Changed: true}, "root", []string{"user"}},
	} {
		for _, op := range []string{"exec", "login", "upload", "download"} {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				p := &envdPlane{failures: []error{missing}}
				deps := p.deps()
				deps.Config.Sandbox.DefaultUser = tc.configured
				deps.IO, _, _, _ = iostreams.Test()
				req := command.Request{Args: []string{"ins-test"}, Flags: map[string]command.FlagValue{"user": tc.flag}}
				var def command.Def
				switch op {
				case "exec":
					def = execDef()
					req.Args = append(req.Args, "true")
					req.DashPos = 1
				case "login":
					def = p.login()
				case "upload":
					def = fileUploadDef()
					req.Args = append(req.Args, "-", "/dst")
					req.Stdin = strings.NewReader("input")
					p.failures[0] = errors.New(fileUnknownUser)
				case "download":
					def = fileDownloadDef()
					req.Args = append(req.Args, "/src", "-")
					p.failures[0] = errors.New(` 401: {"message":" invalid username: 'user' "} `)
				}
				got := invocation.Run(t.Context(), def, req, invocation.FromDeps(deps))
				if !slices.Equal(p.users, tc.want) || (got.ExitCode == 0) != (len(tc.want) == 2) {
					t.Fatalf("users=%v want=%v outcome=%+v", p.users, tc.want, got.Envelope)
				}
				if got.ExitCode != 0 && (op == "upload" || op == "download") && got.ExitCode != output.ExitAuthOrPermission {
					t.Fatalf("file rejection: %+v", got.Envelope)
				}
			})
		}
	}
}

func TestSandboxFallbackProgress(t *testing.T) {
	for _, tc := range []struct {
		def      command.Def
		req      command.Request
		firstErr string
		want     []observe.Event
	}{
		{execDef(), command.Request{Args: []string{"ins-test", "true"}, DashPos: 1}, sandbox.UnknownDefaultUserMessage,
			[]observe.Event{{Phase: observe.ExecProgress, Count: 4}}},
		{fileUploadDef(), command.Request{Args: []string{"ins-test", "-", "/dst"}, Stdin: strings.NewReader("input")}, fileUnknownUser,
			[]observe.Event{{Phase: observe.TransferRead, Count: 2}, {Phase: observe.TransferRead, Count: 5}, {Phase: observe.TransferSent}}},
		{fileDownloadDef(), command.Request{Args: []string{"ins-test", "/src", "-"}}, fileUnknownUser,
			[]observe.Event{{Phase: observe.TransferRead, Count: 10}, {Phase: observe.TransferWritten}, {Phase: observe.Cleanup}}},
	} {
		t.Run(tc.def.Spec.ID, func(t *testing.T) {
			p := &envdPlane{failures: []error{errors.New(tc.firstErr)}, firstRead: 2}
			deps := p.deps()
			deps.IO, _, _, _ = iostreams.Test()
			var events []observe.Event
			deps.Observer = func(e observe.Event) {
				if e.Phase != observe.Started && e.Phase != observe.Completed {
					events = append(events, e)
				}
			}
			got := invocation.Run(t.Context(), tc.def, tc.req, invocation.FromDeps(deps))
			if got.ExitCode != 0 || !slices.Equal(p.users, []string{"user", "root"}) || !slices.Equal(events, tc.want) {
				t.Fatalf("users=%v events=%v want=%v outcome=%+v", p.users, events, tc.want, got.Envelope)
			}
		})
	}
}

func TestLoginShellFallback(t *testing.T) {
	userErr := errors.New("invalid username: 'user'")
	bashErr := connect.NewError(connect.CodeInvalidArgument, errors.New("error starting pty with command '/bin/bash' in dir '/': fork/exec /bin/bash: no such file or directory"))
	for _, tc := range []struct {
		name          string
		configured    string
		failures      []error
		users, shells []string
	}{
		{"missing bash", "alice", []error{bashErr}, []string{"alice", "alice"}, []string{"/bin/bash", "/bin/sh"}},
		{"missing both", "", []error{userErr, bashErr}, []string{"user", "root", "root"}, []string{"/bin/bash", "/bin/bash", "/bin/sh"}},
		{"both shells fail", "", []error{bashErr, bashErr}, []string{"user", "user"}, []string{"/bin/bash", "/bin/sh"}},
		{"both accounts fail", "", []error{userErr, userErr}, []string{"user", "root"}, []string{"/bin/bash", "/bin/bash"}},
		{"established session", "", []error{&pty.StreamError{Err: bashErr}}, []string{"user"}, []string{"/bin/bash"}},
		{"permission denied", "", []error{errors.New("fork/exec /bin/bash: permission denied")}, []string{"user"}, []string{"/bin/bash"}},
		{"missing cwd", "", []error{errors.New("starting /bin/bash: chdir /work: no such file or directory")}, []string{"user"}, []string{"/bin/bash"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &envdPlane{failures: tc.failures}
			deps := p.deps()
			deps.Config.Sandbox.DefaultUser = tc.configured
			got := invocation.Run(t.Context(), p.login(), command.Request{Args: []string{"ins-test"}}, invocation.FromDeps(deps))
			if !slices.Equal(p.users, tc.users) || !slices.Equal(p.shells, tc.shells) || (got.ExitCode == 0) != (len(tc.failures) < len(tc.shells)) {
				t.Fatalf("users=%v shells=%v outcome=%+v", p.users, p.shells, got.Envelope)
			}
		})
	}
}

func TestExecFallbackMatrix(t *testing.T) {
	missingUser := connect.NewError(connect.CodeUnauthenticated, errors.New("error looking up user 'user': user: unknown user user"))
	missingShell := connect.NewError(connect.CodeInvalidArgument, errors.New("error starting command: fork/exec /bin/bash: no such file or directory"))
	for _, tc := range []struct {
		name          string
		failures      []error
		explicit      bool
		stdoutAt      int
		users, shells []string
	}{
		{"both available", nil, false, 0, []string{"user"}, []string{"bash"}},
		{"missing user", []error{missingUser}, false, 0, []string{"user", "root"}, []string{"bash", "bash"}},
		{"missing bash", []error{missingShell}, false, 0, []string{"user", "user"}, []string{"bash", "sh"}},
		{"user then bash", []error{missingUser, missingShell}, false, 0, []string{"user", "root", "root"}, []string{"bash", "bash", "sh"}},
		{"bash then user", []error{missingShell, missingUser}, false, 0, []string{"user", "user", "root"}, []string{"bash", "sh", "sh"}},
		{"explicit user", []error{missingShell, missingUser}, true, 0, []string{"user", "user"}, []string{"bash", "sh"}},
		{"stdout before missing bash", []error{missingShell}, false, 1, []string{"user"}, []string{"bash"}},
		{"stdout on sh", []error{missingShell, missingUser}, false, 2, []string{"user", "user"}, []string{"bash", "sh"}},
		{"repeated bash error", []error{missingShell, missingShell}, false, 0, []string{"user", "user"}, []string{"bash", "sh"}},
		{"repeated user error", []error{missingUser, missingUser}, false, 0, []string{"user", "root"}, []string{"bash", "bash"}},
		{"wrong cwd", []error{errors.New("starting /bin/bash: chdir /work: no such file or directory")}, false, 0, []string{"user"}, []string{"bash"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &envdPlane{failures: tc.failures, stdoutAt: tc.stdoutAt}
			req := command.Request{Args: []string{"ins-test", "true"}, DashPos: 1}
			if tc.explicit {
				req.Flags = map[string]command.FlagValue{"user": {String: "user", Changed: true}}
			}
			got := invocation.Run(t.Context(), execDef(), req, invocation.FromDeps(p.deps()))
			if !slices.Equal(p.users, tc.users) || !slices.Equal(p.shells, tc.shells) || (got.ExitCode == 0) != (len(tc.failures) < len(tc.shells)) {
				t.Fatalf("users=%v shells=%v outcome=%+v", p.users, p.shells, got.Envelope)
			}
		})
	}
}

func TestExecShellFallbackUnavailableOrCanceled(t *testing.T) {
	missing := errors.New("/bin/bash: not found")
	for _, tc := range []string{"unavailable", "canceled"} {
		t.Run(tc, func(t *testing.T) {
			p := &envdPlane{failures: []error{missing}}
			clients := &sandbox.Clients{Commands: p}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc == "canceled" {
				clients.RunSh = p.runSh
				cancel()
			}
			opts := execOptions{User: sandboxUser{name: "user", implicit: true}}
			_, err := opts.runCommand(ctx, clients, "true", nil, sdkcommand.OnOutputConfig{})
			if !errors.Is(err, missing) || !slices.Equal(p.shells, []string{"bash"}) {
				t.Fatalf("shells=%v err=%v", p.shells, err)
			}
		})
	}
}

func TestExecStreamUserFallback(t *testing.T) {
	for _, mode := range []string{"text", "ndjson"} {
		t.Run(mode, func(t *testing.T) {
			p := &envdPlane{failures: []error{errors.New("invalid username: 'user'"), errors.New("/bin/bash: not found")}}
			deps := p.deps()
			streams, _, stdout, stderr := iostreams.Test()
			deps.IO = streams
			deps.Globals = command.Globals{Output: mode, IsNDJSON: mode == "ndjson"}
			req := command.Request{Args: []string{"ins-test", "true"}, DashPos: 1, Flags: map[string]command.FlagValue{"stream": {Bool: true}}}
			got := invocation.Run(t.Context(), execDef(), req, invocation.FromDeps(deps))
			if got.ExitCode != 0 || !slices.Equal(p.users, []string{"user", "root", "root"}) || !slices.Equal(p.shells, []string{"bash", "bash", "sh"}) || stderr.Len() != 0 {
				t.Fatalf("users=%v outcome=%+v stderr=%q", p.users, got.Envelope, stderr)
			}
			if mode == "text" {
				if stdout.String() != "done" {
					t.Fatalf("stdout=%q", stdout)
				}
				return
			}
			decoder := json.NewDecoder(stdout)
			for _, want := range []string{"started", "stdout", "completed"} {
				var event output.NDJSONEvent
				if err := decoder.Decode(&event); err != nil || event.Type != want {
					t.Fatalf("want %s, got %+v err=%v", want, event, err)
				}
			}
			if !errors.Is(decoder.Decode(&output.NDJSONEvent{}), io.EOF) {
				t.Fatal("unexpected extra event")
			}
		})
	}
}

func TestExecRejectsUnsafeRetries(t *testing.T) {
	missing := errors.New("invalid username: 'user'")
	for _, tc := range []struct {
		name   string
		err    error
		output bool
	}{
		{"after output", missing, true},
		{"shell error after stderr", errors.New("/bin/bash: not found"), true},
		{"wrong RPC status", connect.NewError(connect.CodePermissionDenied, missing), false},
		{"wrong account", errors.New("invalid username: 'alice'"), false},
		{"other auth error", connect.NewError(connect.CodeUnauthenticated, errors.New("invalid token")), false},
		{"embedded error", errors.New("transport failure: invalid username: 'user'"), false},
		{"file error", errors.New(fileUnknownUser), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &envdPlane{failures: []error{tc.err}, partialOutput: tc.output}
			req := command.Request{Args: []string{"ins-test", "true"}, DashPos: 1}
			got := invocation.Run(t.Context(), execDef(), req, invocation.FromDeps(p.deps()))
			if got.ExitCode == 0 || !slices.Equal(p.users, []string{"user"}) {
				t.Fatalf("users=%v outcome=%+v", p.users, got.Envelope)
			}
		})
	}
}

func TestUploadReplay(t *testing.T) {
	const payload = "binary\x00content\n"
	for _, source := range []string{"file", "pipe", "reader"} {
		for _, limit := range []int64{0, 3} {
			t.Run(fmt.Sprintf("%s/firstRead=%d", source, limit), func(t *testing.T) {
				p := &envdPlane{failures: []error{errors.New(fileUnknownUser)}, firstRead: limit}
				path := "-"
				var stdin io.Reader
				switch source {
				case "file":
					path = filepath.Join(t.TempDir(), "data")
					if err := os.WriteFile(path, []byte(payload), 0600); err != nil {
						t.Fatal(err)
					}
				case "pipe":
					r, w, err := os.Pipe()
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = r.Close() }()
					if _, err := w.WriteString(payload); err != nil {
						t.Fatal(err)
					}
					if err := w.Close(); err != nil {
						t.Fatal(err)
					}
					stdin = r
				case "reader":
					stdin = struct{ io.Reader }{strings.NewReader(payload)}
				}
				req := command.Request{Args: []string{"ins-test", path, "/dst"}, Stdin: stdin}
				got := invocation.Run(t.Context(), fileUploadDef(), req, invocation.FromDeps(p.deps()))
				first := payload
				if limit > 0 {
					first = payload[:limit]
				}
				if got.ExitCode != 0 || !slices.Equal(p.users, []string{"user", "root"}) || !slices.Equal(p.bodies, []string{first, payload}) {
					t.Fatalf("users=%v bodies=%q outcome=%+v", p.users, p.bodies, got.Envelope)
				}
			})
		}
	}
}

func TestUploadReportsRootRejection(t *testing.T) {
	p := &envdPlane{failures: []error{errors.New("invalid username: 'user'"), errors.New("401: invalid access token")}}
	req := command.Request{Args: []string{"ins-test", "-", "/dst"}, Stdin: strings.NewReader("payload")}
	got := invocation.Run(t.Context(), fileUploadDef(), req, invocation.FromDeps(p.deps()))
	f := got.Envelope.Failure
	if !slices.Equal(p.users, []string{"user", "root"}) || got.ExitCode != output.ExitAuthOrPermission || f == nil || f.Retryable || f.Details["HTTPStatus"] != json.Number("401") {
		t.Fatalf("users=%v outcome=%+v", p.users, got.Envelope)
	}
}

func TestEnvdFileAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name    string
		message string
		auth    bool
	}{
		{"rejected token", `401: {"code":401,"message":"access token present in header but does not match"}`, true},
		{"empty body", "401: ", true},
		{"other user", "401: invalid username: 'other'", true},
		{"extra text", "401: error looking up user 'user': user: unknown user user (other cause)", true},
		{"misleading body", "401: token rejected: invalid username: 'user'", true},
		{"other status", "403: invalid username: 'user'", false},
		{"embedded number", "500: file 401: not found", false},
		{"wrong status width", "4010: rejected", false},
	} {
		for _, def := range []command.Def{fileUploadDef(), fileDownloadDef()} {
			t.Run(def.Spec.ID+"/"+tc.name, func(t *testing.T) {
				p := &envdPlane{failures: []error{errors.New(tc.message)}}
				req := command.Request{Args: []string{"ins-test", "-", "/dst"}, Stdin: strings.NewReader("input")}
				if def.Spec.ID == "instance.file.download" {
					req.Args = []string{"ins-test", "/src", "-"}
				}
				got := invocation.Run(t.Context(), def, req, invocation.FromDeps(p.deps()))
				f := got.Envelope.Failure
				if !slices.Equal(p.users, []string{"user"}) || f == nil || (f.Kind == output.KindAuthOrPermission) != tc.auth {
					t.Fatalf("users=%v failure=%+v", p.users, f)
				}
				if tc.auth && (got.ExitCode != output.ExitAuthOrPermission || f.Code != "FILE_AUTH_FAILED" || f.Retryable || f.Details["HTTPStatus"] != json.Number("401") || f.Details["Operation"] != strings.TrimPrefix(def.Spec.ID, "instance.")) {
					t.Fatalf("exit=%d failure=%+v", got.ExitCode, f)
				}
			})
		}
	}
}
