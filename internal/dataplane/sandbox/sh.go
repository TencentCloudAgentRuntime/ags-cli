package sandbox

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"

	"connectrpc.com/connect"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/pb/process"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/pb/process/processconnect"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/command"
)

// The SDK always starts /bin/bash -l -c. Use the same envd RPC directly
// for images that only provide /bin/sh.
type shRunner struct {
	baseURL, token string
}

func (r shRunner) run(ctx context.Context, cmd string, cfg *command.ProcessConfig, callbacks *command.OnOutputConfig) (*command.Result, error) {
	if cfg == nil {
		cfg = &command.ProcessConfig{}
	}
	req := connect.NewRequest(&process.StartRequest{Process: &process.ProcessConfig{
		Cmd:  "/bin/sh",
		Args: append([]string{"-c", cmd}, cfg.Args...),
		Envs: cfg.Envs,
		Cwd:  cfg.Cwd,
	}})
	if r.token != "" {
		req.Header().Set("X-Access-Token", r.token)
	}
	user := ResolveUser(cfg.User, "")
	req.Header().Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":")))
	req.Header().Set("Keepalive-Ping-Interval", "30")

	client := processconnect.NewProcessClient(&http.Client{}, r.baseURL, connect.WithProtoJSON())
	stream, err := client.Start(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()

	var result command.Result
	for stream.Receive() {
		event := stream.Msg().GetEvent()
		if end := event.GetEnd(); end != nil {
			result.ExitCode, result.Error = end.GetExitCode(), end.Error
			return &result, nil
		}
		data := event.GetData()
		if out := data.GetStdout(); len(out) > 0 {
			result.Stdout = append(result.Stdout, out...)
			if callbacks != nil && callbacks.OnStdout != nil {
				callbacks.OnStdout(out)
			}
		}
		if out := data.GetStderr(); len(out) > 0 {
			result.Stderr = append(result.Stderr, out...)
			if callbacks != nil && callbacks.OnStderr != nil {
				callbacks.OnStderr(out)
			}
		}
	}
	if err := stream.Err(); err != nil {
		return nil, err
	}
	return nil, io.ErrUnexpectedEOF
}
