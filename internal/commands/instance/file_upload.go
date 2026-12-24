package instance

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"

	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/filesystem"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func fileUploadDef() command.Def {
	spec := command.Spec{
		ID:    "instance.file.upload",
		Path:  []string{"instance", "file", "upload"},
		Use:   "upload <instance-id> <local-path|-> <remote-path>",
		Short: "Upload a file to sandbox",
		Args: []command.ArgSpec{
			{Name: "instance-id", Required: true},
			{Name: "local-path", Required: true},
			{Name: "remote-path", Required: true},
		},
		Flags: []command.FlagSpec{
			{Name: "user", Usage: "User for file operations", Type: command.FlagString},
		},
		SupportsJSON: true,
		Output: command.OutputSpec{
			DataType: "FileUploadResult",
			Effects:  []string{"update:instance"},
		},
		Failures: []string{"INVALID_LOCAL_PATH", "FILE_AUTH_FAILED"},
	}

	return command.Def{
		Spec:   spec,
		Groups: fileGroups(),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					return runUpload(ctx, req, deps)
				}),
			}, nil
		},
	}
}

func runUpload(ctx context.Context, req command.Request, deps command.Deps) (*command.Result, error) {
	instanceID := req.ArgValues["instance-id"]
	localPath := req.ArgValues["local-path"]
	remotePath := req.ArgValues["remote-path"]
	if instanceID == "" && len(req.Args) > 0 {
		instanceID = req.Args[0]
	}
	if localPath == "" && len(req.Args) > 1 {
		localPath = req.Args[1]
	}
	if remotePath == "" && len(req.Args) > 2 {
		remotePath = req.Args[2]
	}

	reader, localSize, cleanup, err := uploadReader(localPath, req.Input(deps))
	if err != nil {
		return nil, err
	}
	defer cleanup()

	if err := deps.Config.Validate(); err != nil {
		return nil, err
	}
	clients, err := deps.Sandbox(ctx, instanceID)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to instance %s: %w", instanceID, err)
	}
	user := resolveSandboxUser(req, deps.Config)
	write := func(name string, src io.Reader) (*filesystem.WriteInfo, error) {
		info, err := clients.Files.Write(ctx, remotePath, src, &filesystem.WriteConfig{User: name})
		return info, classifyFileError(err)
	}
	// A pipe can implement io.Seeker and still reject Seek. Replay the
	// consumed prefix followed by any unread input, even after a partial read.
	var consumed bytes.Buffer
	seeker, seekable := reader.(io.Seeker)
	replayInput := localPath == "-" || !seekable
	first := reader
	if replayInput && user.implicit {
		first = io.TeeReader(reader, &consumed)
	}
	info, err := write(user.name, first)
	if user.retryAsRoot(ctx, err) {
		if replayInput {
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
	data := map[string]any{
		"Operation": "upload",
		"Path":      info.Path,
		"LocalPath": localPath,
		"Size":      localSize,
	}
	return &command.Result{Data: data, Text: func(w io.Writer) { fmt.Fprintf(w, "Uploaded %s -> %s\n", localPath, info.Path) }}, nil
}

func uploadReader(localPath string, stdin io.Reader) (io.Reader, int64, func(), error) {
	if localPath == "-" {
		if stdin == nil {
			return nil, 0, func() {}, output.NewUsageError("INVALID_LOCAL_PATH", "stdin is unavailable", "Provide an existing local file path or pipe data to stdin.")
		}
		return stdin, -1, func() {}, nil
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return nil, 0, func() {}, output.NewUsageError("INVALID_LOCAL_PATH", fmt.Sprintf("failed to stat local file: %v", err), "Provide an existing local file path or use - for stdin.").WithCause(err)
	}
	f, err := os.Open(localPath)
	if err != nil {
		return nil, 0, func() {}, output.NewUsageError("INVALID_LOCAL_PATH", fmt.Sprintf("failed to open local file: %v", err), "Ensure the local file exists and is readable.").WithCause(err)
	}
	return f, info.Size(), func() { _ = f.Close() }, nil
}
