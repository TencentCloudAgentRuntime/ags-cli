package sandbox

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/pb/process"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/pb/process/processconnect"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/command"
)

func TestRunSh(t *testing.T) {
	const cmd = "'printf' 'two words'"
	cwd, failure := "/work", "exit status 9"
	handler := connect.NewServerStreamHandler(processconnect.ProcessStartProcedure,
		func(_ context.Context, req *connect.Request[process.StartRequest], stream *connect.ServerStream[process.StartResponse]) error {
			h := req.Header()
			if h.Get("Authorization") != "Basic cm9vdDo=" || h.Get("X-Access-Token") != "test-token" || h.Get("Keepalive-Ping-Interval") != "30" {
				t.Error("missing envd headers")
			}
			p := req.Msg.GetProcess()
			if p.GetCmd() != "/bin/sh" || !slices.Equal(p.GetArgs(), []string{"-c", cmd}) || p.GetCwd() != cwd || p.GetEnvs()["KEY"] != "value" || req.Msg.GetPty() != nil {
				t.Errorf("unexpected process: %v", req.Msg)
			}
			for _, event := range []*process.ProcessEvent{
				{Event: &process.ProcessEvent_Start{Start: &process.ProcessEvent_StartEvent{Pid: 42}}},
				{Event: &process.ProcessEvent_Data{Data: &process.ProcessEvent_DataEvent{Output: &process.ProcessEvent_DataEvent_Stdout{Stdout: []byte("hello")}}}},
				{Event: &process.ProcessEvent_Data{Data: &process.ProcessEvent_DataEvent{Output: &process.ProcessEvent_DataEvent_Stderr{Stderr: []byte("oops")}}}},
				{Event: &process.ProcessEvent_Data{Data: &process.ProcessEvent_DataEvent{Output: &process.ProcessEvent_DataEvent_Stdout{Stdout: []byte("!")}}}},
				{Event: &process.ProcessEvent_End{End: &process.ProcessEvent_EndEvent{ExitCode: 9, Error: &failure}}},
			} {
				if err := stream.Send(&process.StartResponse{Event: event}); err != nil {
					return err
				}
			}
			return nil
		})
	server := httptest.NewServer(handler)
	defer server.Close()
	runner := shRunner{baseURL: server.URL, token: "test-token"}
	var stdout, stderr strings.Builder
	got, err := runner.run(t.Context(), cmd, &command.ProcessConfig{
		User: "root", Cwd: &cwd, Envs: map[string]string{"KEY": "value"},
	}, &command.OnOutputConfig{
		OnStdout: func(data []byte) { stdout.Write(data) },
		OnStderr: func(data []byte) { stderr.Write(data) },
	})
	if err != nil || got.ExitCode != 9 || got.Error == nil || *got.Error != failure ||
		string(got.Stdout) != "hello!" || string(got.Stderr) != "oops" || stdout.String() != "hello!" || stderr.String() != "oops" {
		t.Fatalf("result=%+v err=%v stdout=%q stderr=%q", got, err, stdout.String(), stderr.String())
	}
}

func TestRunShStreamErrors(t *testing.T) {
	server := httptest.NewServer(connect.NewServerStreamHandler(processconnect.ProcessStartProcedure,
		func(_ context.Context, req *connect.Request[process.StartRequest], stream *connect.ServerStream[process.StartResponse]) error {
			if req.Msg.GetProcess().GetArgs()[1] == "rejected" {
				return connect.NewError(connect.CodeUnauthenticated, errors.New(UnknownDefaultUserMessage))
			}
			return stream.Send(&process.StartResponse{Event: &process.ProcessEvent{
				Event: &process.ProcessEvent_Start{Start: &process.ProcessEvent_StartEvent{Pid: 42}},
			}})
		}))
	defer server.Close()
	runner := shRunner{baseURL: server.URL}
	if got, err := runner.run(t.Context(), "rejected", nil, nil); got != nil || connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("rejected: result=%+v err=%v", got, err)
	}
	if got, err := runner.run(t.Context(), "truncated", nil, nil); got != nil || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated: result=%+v err=%v", got, err)
	}
}
