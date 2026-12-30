package instance

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func fileDownloadDef() command.Def {
	spec := command.Spec{
		ID:    "instance.file.download",
		Path:  []string{"instance", "file", "download"},
		Use:   "download <instance-id> <remote-path> <local-path|->",
		Short: "Download a file from sandbox",
		Args: []command.ArgSpec{
			{Name: "instance-id", Required: true},
			{Name: "remote-path", Required: true},
			{Name: "local-path", Required: true},
		},
		Flags: []command.FlagSpec{
			{Name: "user", Usage: "User for file operations", Type: command.FlagString},
		},
		SupportsJSON: true,
		Output:       command.OutputSpec{DataType: "FileDownloadResult"},
		Failures:     []string{"INVALID_LOCAL_PATH", "STDOUT_CONFLICT", "FILE_AUTH_FAILED"},
	}
	return command.Def{
		Spec:   spec,
		Groups: fileGroups(),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					return runDownload(ctx, req, deps)
				}),
			}, nil
		},
	}
}

func runDownload(ctx context.Context, req command.Request, deps command.Deps) (*command.Result, error) {
	if err := req.InputSource.RequireLocal(); err != nil {
		return nil, err
	}
	instanceID := req.ArgValues["instance-id"]
	remotePath := req.ArgValues["remote-path"]
	localPath := req.ArgValues["local-path"]
	if instanceID == "" && len(req.Args) > 0 {
		instanceID = req.Args[0]
	}
	if remotePath == "" && len(req.Args) > 1 {
		remotePath = req.Args[1]
	}
	if localPath == "" && len(req.Args) > 2 {
		localPath = req.Args[2]
	}

	if err := deps.Config.Validate(); err != nil {
		return nil, err
	}
	if localPath == "-" && deps.Globals.IsJSON {
		return nil, output.NewError(failure.StdoutConflict,
			"cannot use -o json with stdout download (-)",
			"Use a file path instead of - when using -o json.")
	}
	return Download(ctx, req, deps, instanceID, remotePath, func(reader io.Reader) (*command.Result, error) {
		return writeDownloadResult(reader, -1, remotePath, localPath, deps.IO.Out)
	})
}

func writeDownloadResult(reader io.Reader, size int64, remotePath, localPath string, stdout io.Writer) (*command.Result, error) {
	if localPath == "-" {
		if _, err := io.Copy(stdout, reader); err != nil {
			return nil, output.WithContext(err, map[string]any{"Stage": "file_transfer", "Operation": "copy", "Path": "stdout"})
		}
		return &command.Result{StreamDone: true}, nil
	}
	f, err := os.Create(localPath)
	if err != nil {
		return nil, output.NewError(failure.InvalidLocalPath, fmt.Sprintf("failed to create local file: %v", err), "Ensure the destination path is writable.").WithCause(err)
	}
	defer func() { _ = f.Close() }()
	n, err := io.Copy(f, reader)
	if err != nil {
		return nil, output.WithContext(err, map[string]any{"Stage": "file_transfer", "Operation": "copy", "Path": localPath})
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if size >= 0 {
		n = size
	}
	data := map[string]any{"Operation": "download", "Path": remotePath, "LocalPath": localPath, "Size": n}
	return &command.Result{Data: data, Text: func(w io.Writer) {
		fmt.Fprintf(w, "Downloaded %s -> %s (%s)\n", remotePath, localPath, output.FormatSize(n))
	}}, nil
}
