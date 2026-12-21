package instance

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/filesystem"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
)

func TestFileUploadUploadsWithTestDataPlane(t *testing.T) {
	setupConfig(t)
	dp := &fakeFileUploadFileDataPlane{}

	localPath := filepath.Join(t.TempDir(), "data.txt")
	if err := os.WriteFile(localPath, []byte("hello"), 0o600); err != nil {
		t.Fatalf("write local file: %v", err)
	}
	ios, _, stdout, _ := iostreams.Test()
	runtime, err := fileUploadDef().Build(command.Deps{Sandbox: dp.connect, IO: ios})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-1", localPath, "/tmp/data.txt"},
		ArgValues: map[string]string{
			"instance-id": "ins-1",
			"local-path":  localPath,
			"remote-path": "/tmp/data.txt",
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if dp.uploadInstanceID != "ins-1" || dp.uploadBody != "hello" {
		t.Fatalf("dp=%#v", dp)
	}
	data := result.Data.(map[string]any)
	if data["Operation"] != "upload" || data["Path"] != "/tmp/data.txt" {
		t.Fatalf("data=%#v", data)
	}
	result.Text(stdout)
	if !strings.Contains(stdout.String(), "Uploaded") {
		t.Fatalf("stdout=%q", stdout.String())
	}
}

func TestFileUploadUploadsStdin(t *testing.T) {
	setupConfig(t)
	dp := &fakeFileUploadFileDataPlane{}

	ios, stdin, _, _ := iostreams.Test()
	stdin.WriteString("from stdin")
	runtime, err := fileUploadDef().Build(command.Deps{Sandbox: dp.connect, IO: ios, Stdin: stdin})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:  []string{"ins-1", "-", "/tmp/stdin.txt"},
		Stdin: stdin,
		ArgValues: map[string]string{
			"instance-id": "ins-1",
			"local-path":  "-",
			"remote-path": "/tmp/stdin.txt",
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if dp.uploadBody != "from stdin" {
		t.Fatalf("uploadBody=%q", dp.uploadBody)
	}
}

func TestFileUploadRejectsMissingLocalFile(t *testing.T) {
	setupConfig(t)
	runtime, err := fileUploadDef().Build(command.Deps{IO: testIO()})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-1", filepath.Join(t.TempDir(), "missing"), "/tmp/data.txt"},
	})
	if err == nil || !strings.Contains(err.Error(), "failed to stat local file") {
		t.Fatalf("error=%v, want invalid local path", err)
	}
}

type fakeFileUploadFileDataPlane struct {
	sandbox.Files
	uploadInstanceID string
	uploadBody       string
}

func (f *fakeFileUploadFileDataPlane) connect(_ context.Context, id string) (*sandbox.Clients, error) {
	f.uploadInstanceID = id
	return &sandbox.Clients{Files: f}, nil
}
func (f *fakeFileUploadFileDataPlane) Write(_ context.Context, remotePath string, r io.Reader, _ *filesystem.WriteConfig) (*filesystem.WriteInfo, error) {
	body, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	f.uploadBody = string(body)
	return &filesystem.WriteInfo{Path: remotePath}, nil
}
