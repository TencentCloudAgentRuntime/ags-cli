package instance

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestTransferReadCumulative(t *testing.T) {
	var counts []int64
	ctx := observe.WithObserver(t.Context(), func(e observe.Event) {
		if e.Phase == observe.TransferRead {
			counts = append(counts, e.Count)
		}
	})
	r := progressReader{ctx: ctx, Reader: strings.NewReader("1234567")}
	for range 3 {
		if _, err := r.Read(make([]byte, 3)); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(counts, []int64{3, 6, 7}) {
		t.Fatalf("bytes read: %v", counts)
	}
}

func TestUploadRedirectedFileRewindsToInitialOffset(t *testing.T) {
	const prefix = "skip this:"
	payload := strings.Repeat("x", (4<<20)+1)
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(prefix+payload), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(int64(len(prefix)), io.SeekStart); err != nil {
		t.Fatal(err)
	}
	p := &envdPlane{failures: []error{errors.New(fileUnknownUser)}}
	req := command.Request{Args: []string{"ins-test", "-", "/dst"}, Stdin: f}
	got := invocation.Run(t.Context(), fileUploadDef(), req, invocation.FromDeps(p.deps()))
	if got.ExitCode != 0 || !slices.Equal(p.users, []string{"user", "root"}) || !slices.Equal(p.bodies, []string{payload, payload}) {
		t.Fatalf("redirected file replay failed: users=%v outcome=%+v", p.users, got.Envelope)
	}
}

func TestUploadPipeReplayLimit(t *testing.T) {
	const limit = 4 << 20
	for _, tc := range []struct {
		name     string
		size     int
		rejected bool
	}{
		{"exact limit", limit, true},
		{"overflow", limit + 1, true},
		{"large successful upload", limit + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.Close() }()
			payload := strings.Repeat("z", tc.size)
			done := make(chan error, 1)
			go func() {
				_, err := w.WriteString(payload)
				done <- errors.Join(err, w.Close())
			}()

			p := &envdPlane{}
			if tc.rejected {
				p.failures = []error{errors.New(fileUnknownUser)}
			}
			req := command.Request{Args: []string{"ins-test", "-", "/dst"}, Stdin: r}
			got := invocation.Run(t.Context(), fileUploadDef(), req, invocation.FromDeps(p.deps()))
			if len(p.bodies) == 0 || p.bodies[0] != payload {
				t.Fatalf("incomplete initial upload: %+v", got.Envelope)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if tc.rejected && tc.size > limit {
				f := got.Envelope.Failure
				if !slices.Equal(p.users, []string{"user"}) || got.ExitCode != output.ExitAuthOrPermission || f == nil ||
					f.Code != "FILE_AUTH_FAILED" || !strings.Contains(f.Message, "4 MiB") ||
					!strings.Contains(f.Message, "--user root") || !strings.Contains(f.Message, "local file path") {
					t.Fatalf("users=%v failure=%+v", p.users, f)
				}
				return
			}
			wantUsers, wantBodies := []string{"user"}, []string{payload}
			if tc.rejected {
				wantUsers, wantBodies = append(wantUsers, "root"), append(wantBodies, payload)
			}
			if got.ExitCode != 0 || !slices.Equal(p.users, wantUsers) || !slices.Equal(p.bodies, wantBodies) {
				t.Fatalf("users=%v outcome=%+v", p.users, got.Envelope)
			}
		})
	}
}

func TestUploadReplayDiscardsOverflow(t *testing.T) {
	var replay uploadReplay
	chunk := make([]byte, 65537)
	for i := range 256 {
		if n, err := replay.Write(chunk); n != len(chunk) || err != nil {
			t.Fatalf("write %d: n=%d err=%v", i, n, err)
		}
		if cap(replay.data) > 4<<20 || ((i+1)*len(chunk) > 4<<20 && (!replay.overflow || replay.data != nil)) {
			t.Fatalf("write %d: capacity=%d overflow=%t", i, cap(replay.data), replay.overflow)
		}
	}
}
