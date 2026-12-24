package instance

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/filesystem"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Upload transfers a caller-provided stream. The caller owns local file policy.
func Upload(ctx context.Context, req command.Request, deps command.Deps, instanceID, remotePath string, reader io.Reader) (*filesystem.WriteInfo, error) {
	if err := deps.Config.Validate(); err != nil {
		return nil, err
	}
	clients, err := deps.Sandbox(ctx, instanceID)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to instance %s: %w", instanceID, err)
	}
	user := resolveSandboxUser(req, deps.Config)
	// A replay starts at byte zero. Report only newly reached offsets.
	progress := &progressReader{ctx: ctx}
	write := func(name string, src io.Reader) (*filesystem.WriteInfo, error) {
		progress.Reader, progress.total = src, 0
		info, err := clients.Files.Write(ctx, remotePath, progress, &filesystem.WriteConfig{User: name})
		return info, classifyFileError(err)
	}
	// For non-seekable input, replay the consumed prefix and any unread bytes.
	var consumed bytes.Buffer
	seeker, seekable := reader.(io.Seeker)
	first := reader
	if !seekable && user.implicit {
		first = io.TeeReader(reader, &consumed)
	}
	info, err := write(user.name, first)
	if user.retryAsRoot(ctx, err) {
		if !seekable {
			reader = io.MultiReader(&consumed, reader)
		} else if _, err := seeker.Seek(0, io.SeekStart); err != nil {
			return nil, fmt.Errorf("failed to rewind local file: %w", err)
		}
		info, err = write("root", reader)
	}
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
func Download(ctx context.Context, req command.Request, deps command.Deps, instanceID, remotePath string, consume func(io.Reader) (*command.Result, error)) (*command.Result, error) {
	clients, err := deps.Sandbox(ctx, instanceID)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to instance %s: %w", instanceID, err)
	}
	dlCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer observe.Emit(ctx, observe.Cleanup, 0)
	user := resolveSandboxUser(req, deps.Config)
	read := func(name string) (io.Reader, error) {
		reader, err := clients.Files.Read(dlCtx, remotePath, &filesystem.ReadConfig{User: name})
		if err != nil {
			if closer, ok := reader.(io.Closer); ok {
				_ = closer.Close()
			}
			return nil, classifyFileError(err)
		}
		return reader, nil
	}
	reader, err := read(user.name)
	if user.retryAsRoot(ctx, err) {
		reader, err = read("root")
	}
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
	total, reported int64
}

func (r *progressReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.total += int64(n)
	if r.total > r.reported {
		r.reported = r.total
		observe.Emit(r.ctx, observe.TransferRead, r.total)
	}
	return n, err
}
