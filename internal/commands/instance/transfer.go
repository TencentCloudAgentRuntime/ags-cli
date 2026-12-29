package instance

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/filesystem"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

const uploadReplayLimit = 4 << 20

// uploadReplay retains only the consumed prefix. Overflow disables retries
// without interrupting the original upload or spilling stdin to disk.
type uploadReplay struct {
	data     []byte
	overflow bool
}

func (r *uploadReplay) Write(p []byte) (int, error) {
	if r.overflow || len(p) > uploadReplayLimit-len(r.data) {
		r.data, r.overflow = nil, true
		return len(p), nil
	}
	// Bound capacity too, even for uneven reads near the limit.
	if n := len(r.data) + len(p); n > cap(r.data) {
		buf := make([]byte, len(r.data), min(uploadReplayLimit, max(n, 2*cap(r.data))))
		copy(buf, r.data)
		r.data = buf
	}
	r.data = append(r.data, p...)
	return len(p), nil
}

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
	// Report only newly reached offsets across both attempts.
	progress := &progressReader{ctx: ctx}
	write := func(name string, src io.Reader) (*filesystem.WriteInfo, error) {
		progress.Reader, progress.total = src, 0
		info, err := clients.Files.Write(ctx, remotePath, progress, &filesystem.WriteConfig{User: name})
		return info, classifyFileError(err)
	}
	var consumed uploadReplay
	var rewind io.Seeker
	var start int64
	first := reader
	if user.implicit {
		// Pipes and FIFOs implement io.Seeker through *os.File but return ESPIPE.
		if seeker, ok := reader.(io.Seeker); ok {
			if offset, err := seeker.Seek(0, io.SeekCurrent); err == nil {
				rewind, start = seeker, offset
			}
		}
		if rewind == nil {
			first = io.TeeReader(reader, &consumed)
		}
	}
	info, err := write(user.name, first)
	if user.retryAsRoot(ctx, err) {
		switch {
		case consumed.overflow:
			err = output.NewCLIError(&output.Failure{
				Code: string(failure.FileAuthFailed), Kind: output.KindAuthOrPermission,
				Message: "Sandbox user 'user' is missing and input exceeded the 4 MiB replay limit. Retry with --user root or a local file path.",
				Fix:     "Provide --user root or upload from a local file path.",
				Details: map[string]any{"HTTPStatus": http.StatusUnauthorized},
			}).WithCause(err)
		case rewind != nil:
			if _, err := rewind.Seek(start, io.SeekStart); err != nil {
				return nil, fmt.Errorf("failed to rewind local file: %w", err)
			}
			info, err = write("root", reader)
		default:
			info, err = write("root", io.MultiReader(bytes.NewReader(consumed.data), reader))
		}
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
