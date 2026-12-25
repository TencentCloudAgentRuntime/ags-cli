//go:build unix

package instance

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
)

func TestUploadFIFOReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input.fifo")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- os.WriteFile(path, []byte("payload"), 0600)
	}()
	p := &envdPlane{failures: []error{errors.New(fileUnknownUser)}, firstRead: 3}
	req := command.Request{Args: []string{"ins-test", path, "/dst"}}
	got := invocation.Run(t.Context(), fileUploadDef(), req, invocation.FromDeps(p.deps()))
	if got.ExitCode != 0 || !slices.Equal(p.users, []string{"user", "root"}) || !slices.Equal(p.bodies, []string{"pay", "payload"}) {
		t.Fatalf("users=%v bodies=%q outcome=%+v", p.users, p.bodies, got.Envelope)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
