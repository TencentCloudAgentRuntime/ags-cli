package instance

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/filesystem"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Upload transfers a caller-provided stream. The caller owns local file policy.
func Upload(ctx context.Context, deps command.Deps, instanceID, remotePath, user string, reader io.Reader) (*filesystem.WriteInfo, error) {
	if err := deps.Config.Validate(); err != nil {
		return nil, err
	}
	clients, err := deps.Sandbox(ctx, instanceID)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to instance %s: %w", instanceID, err)
	}
	info, err := clients.Files.Write(ctx, remotePath, &progressReader{ctx: ctx, Reader: reader}, &filesystem.WriteConfig{User: sandbox.ResolveUser(user, config.Resolve(deps.Config).Sandbox.DefaultUser)})
	err = output.WithContext(err, map[string]any{"Stage": "remote_execute", "Operation": "file.upload", "InstanceId": instanceID})
	if err != nil {
		return nil, fmt.Errorf("failed to upload file: %w", err)
	}

	observe.Emit(ctx, observe.TransferSent, 0)
	return info, nil
}

// Download keeps the SDK response alive only while the consumer is reading.
// The SDK's auto-close reader closes on EOF, so cancellation is essential on
// short reads, including size-limit and local write failures.
func Download(ctx context.Context, deps command.Deps, instanceID, remotePath, user string, consume func(io.Reader) (*command.Result, error)) (*command.Result, error) {
	clients, err := deps.Sandbox(ctx, instanceID)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to instance %s: %w", instanceID, err)
	}
	dlCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer observe.Emit(ctx, observe.Cleanup, 0)
	reader, err := clients.Files.Read(dlCtx, remotePath, &filesystem.ReadConfig{User: sandbox.ResolveUser(user, config.Resolve(deps.Config).Sandbox.DefaultUser)})
	if closer, ok := reader.(io.Closer); ok {
		defer func() { _ = closer.Close() }()
	}
	err = output.WithContext(err, map[string]any{"Stage": "remote_execute", "Operation": "file.download", "InstanceId": instanceID})
	if err != nil {
		return nil, fmt.Errorf("failed to read remote file: %w", err)
	}

	result, err := consume(&progressReader{ctx: ctx, Reader: reader})
	if err == nil {
		observe.Emit(ctx, observe.TransferWritten, 0)
	}
	return result, err
}

type progressReader struct {
	ctx context.Context
	io.Reader
	total int64
}

func (r *progressReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.total += int64(n)
		observe.Emit(r.ctx, observe.TransferRead, r.total)
	}
	return n, err
}
