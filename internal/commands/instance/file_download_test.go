package instance

import (
	"bytes"
	"context"
	"errors"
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

func TestFileDownloadDownloadsWithTestDataPlane(t *testing.T) {
	setupConfig(t)
	dp := &fakeFileDownloadFileDataPlane{downloadBody: "hello"}

	localPath := filepath.Join(t.TempDir(), "data.txt")
	ios, _, stdout, _ := iostreams.Test()
	runtime, err := fileDownloadDef().Build(command.Deps{Sandbox: dp.connect, IO: ios})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-1", "/tmp/data.txt", localPath},
		ArgValues: map[string]string{
			"instance-id": "ins-1",
			"remote-path": "/tmp/data.txt",
			"local-path":  localPath,
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if dp.downloadInstanceID != "ins-1" || dp.downloadPath != "/tmp/data.txt" {
		t.Fatalf("dp=%#v", dp)
	}
	body, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatalf("read local file: %v", err)
	}
	if string(body) != "hello" {
		t.Fatalf("body=%q", body)
	}
	data := result.Data.(map[string]any)
	if data["Operation"] != "download" || data["Size"] != int64(5) {
		t.Fatalf("data=%#v", data)
	}
	result.Text(stdout)
	if !strings.Contains(stdout.String(), "Downloaded") {
		t.Fatalf("stdout=%q", stdout.String())
	}
}

func TestFileDownloadDownloadsToStdout(t *testing.T) {
	setupConfig(t)
	dp := &fakeFileDownloadFileDataPlane{downloadBody: "stdout"}

	ios, _, stdout, _ := iostreams.Test()
	runtime, err := fileDownloadDef().Build(command.Deps{Sandbox: dp.connect, IO: ios})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-1", "/tmp/data.txt", "-"},
		ArgValues: map[string]string{
			"instance-id": "ins-1",
			"remote-path": "/tmp/data.txt",
			"local-path":  "-",
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if !result.StreamDone || stdout.String() != "stdout" {
		t.Fatalf("result=%#v stdout=%q", result, stdout.String())
	}
}

func TestWriteDownloadResultRejectsBadLocalPath(t *testing.T) {
	_, err := writeDownloadResult(bytes.NewBufferString("x"), 1, "/remote", filepath.Join(t.TempDir(), "missing", "file"), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "failed to create local file") {
		t.Fatalf("error=%v, want invalid local path", err)
	}
}

type fakeFileDownloadFileDataPlane struct {
	sandbox.Files
	downloadInstanceID string
	downloadPath       string
	downloadBody       string
	readCtx            context.Context
	closed             bool
}

func (f *fakeFileDownloadFileDataPlane) connect(_ context.Context, id string) (*sandbox.Clients, error) {
	f.downloadInstanceID = id
	return &sandbox.Clients{Files: f}, nil
}
func (f *fakeFileDownloadFileDataPlane) Read(ctx context.Context, remotePath string, _ *filesystem.ReadConfig) (io.Reader, error) {
	f.downloadPath = remotePath
	f.readCtx = ctx
	return &downloadBody{Reader: strings.NewReader(f.downloadBody), files: f}, nil
}

type failedDownloadReader struct{}

func (failedDownloadReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func TestDownloadStreamFailureIsReported(t *testing.T) {
	result, err := writeDownloadResult(failedDownloadReader{}, -1, "remote", "-", io.Discard)
	if result != nil || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("result=%v err=%v", result, err)
	}
}

type downloadBody struct {
	io.Reader
	files *fakeFileDownloadFileDataPlane
}

func (b *downloadBody) Close() error { b.files.closed = true; return nil }

func TestDownloadReleasesStreamOnEarlyReturn(t *testing.T) {
	setupConfig(t)
	for _, mode := range []string{"create", "write"} {
		t.Run(mode, func(t *testing.T) {
			files := &fakeFileDownloadFileDataPlane{downloadBody: "bytes"}
			streams := testIO()
			path := filepath.Join(t.TempDir(), "missing", "file")
			if mode == "write" {
				path = "-"
				reader, writer := io.Pipe()
				_ = reader.Close()
				defer func() { _ = writer.Close() }()
				streams.Out = writer
			}
			deps := command.Deps{IO: streams, Sandbox: files.connect}
			_, err := runDownload(t.Context(), command.Request{Args: []string{"ins-test", "/remote", path}}, deps)
			if err == nil || (mode == "write" && !errors.Is(err, io.ErrClosedPipe)) || (mode == "create" && !errors.Is(err, os.ErrNotExist)) {
				t.Fatalf("unexpected download error: %v", err)
			}
			if files.readCtx == nil || !errors.Is(files.readCtx.Err(), context.Canceled) || !files.closed || t.Context().Err() != nil {
				t.Fatalf("ctx=%v closed=%t", files.readCtx, files.closed)
			}
		})
	}
}
