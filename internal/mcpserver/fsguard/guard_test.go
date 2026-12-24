package fsguard

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestGuardBoundaries(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "nested")
	outside := t.TempDir()
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "s"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Guard{}).Resolve("file"); err == nil {
		t.Fatal("no roots")
	}
	g, err := Open([]string{dir, nested})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	for _, bad := range []string{"relative", dir + "/example/", dir + "/example/.", dir + "/../x", dir + "/nested/../x", outside + "/s", dir + "suffix/file"} {
		if _, err := g.Resolve(bad); err == nil {
			t.Errorf("allowed %s", bad)
		}
	}
	get := func(name string) Path {
		p, err := g.Resolve(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	realNested, err := filepath.EvalSymlinks(nested)
	if p := get("nested/file"); err != nil || p.root.Name() != realNested {
		t.Fatal("not longest prefix")
	}
	t.Run("symlink escape", func(t *testing.T) {
		symlinkDir(t, outside, filepath.Join(dir, "escape"))
		escape := get("escape/s")
		if _, err := escape.Read(); err == nil {
			t.Fatal("symlink read")
		}
		if _, err := escape.Write(t.Context(), strings.NewReader("data"), true); err == nil {
			t.Fatal("symlink write")
		}
	})
	if err := os.WriteFile(filepath.Join(dir, "large"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(dir, "large"), UploadLimit+1); err != nil {
		t.Fatal(err)
	}
	if _, err := get("large").Read(); err == nil || output.ClassifyError(err).Failure.Code != "OUTPUT_TOO_LARGE" {
		t.Fatal("oversized upload")
	}
	if _, err := ReadLimited(io.LimitReader(zeros{}, InlineLimit+1), InlineLimit); err == nil || output.ClassifyError(err).Failure.Code != "OUTPUT_TOO_LARGE" {
		t.Fatal("inline truncation")
	}
	if b, err := ReadLimited(io.LimitReader(zeros{}, InlineLimit), InlineLimit); err != nil || len(b) != InlineLimit {
		t.Fatal("rejected exact limit")
	}
	dst := get("dest")
	if _, err := dst.Write(t.Context(), zeros{}, false); err == nil || output.ClassifyError(err).Failure.Code != "OUTPUT_TOO_LARGE" {
		t.Fatal("download truncation")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := dst.Write(ctx, strings.NewReader("canceled"), false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			_, err := dst.Write(t.Context(), strings.NewReader("first"), false)
			if err == nil {
				wins.Add(1)
			} else if !errors.Is(err, os.ErrExist) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Errorf("%d commits", wins.Load())
	}
	if _, err := dst.Write(t.Context(), strings.NewReader("second"), false); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if b, err := dst.Read(); err != nil || string(b) != "first" {
		t.Fatal("clobbered")
	}
	if _, err := dst.Write(t.Context(), strings.NewReader("new"), true); err != nil {
		t.Fatal(err)
	}
	if paths, _ := filepath.Glob(dir + "/.agr-*"); len(paths) != 0 {
		t.Fatalf("leaks %v", paths)
	}
}

func TestResolveRequiresAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	for _, roots := range [][]string{{dir}, {dir, t.TempDir()}} {
		g, err := Open(roots)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		if _, err := g.Resolve("a"); err == nil {
			t.Errorf("%d roots accepted a relative path", len(roots))
		}
		if _, err := g.Resolve(filepath.Join(dir, "a")); err != nil {
			t.Errorf("%d roots rejected an absolute path: %v", len(roots), err)
		}
	}
}

func symlinkDir(t *testing.T, dir, alias string) {
	t.Helper()
	if err := os.Symlink(dir, alias); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("creating directory symlinks requires Windows developer mode or elevated privileges: %v", err)
		}
		t.Fatal(err)
	}
}

func TestSymlinkedAllowDir(t *testing.T) {
	real := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	symlinkDir(t, real, alias)
	child, err := os.MkdirTemp(alias, "nested-")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{alias, child} {
		normalized, err := filepath.EvalSymlinks(dir)
		if err != nil || dir == normalized {
			t.Fatalf("expected symlink: %q -> %q %v", dir, normalized, err)
		}
		g, err := Open([]string{dir})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		path := func(base, name string) Path {
			p, err := g.Resolve(filepath.Join(base, name))
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		if _, err := path(dir, "file").Write(t.Context(), strings.NewReader("ok"), false); err != nil {
			t.Fatal(err)
		}
		for _, base := range []string{dir, normalized} {
			if data, err := path(base, "file").Read(); err != nil || string(data) != "ok" {
				t.Fatalf("%s: %q %v", base, data, err)
			}
		}
		if err := os.Symlink(filepath.Dir(real), filepath.Join(dir, "escape")); err != nil {
			t.Fatal(err)
		}
		if _, err := path(dir, "escape/file").Write(t.Context(), strings.NewReader("outside"), true); err == nil {
			t.Fatal("escaped symlink")
		}
	}
}

// A failed source may coincide with a cleanup error. Replace the temporary
// name with a non-empty directory to make Remove fail even when run as root.
type failingSource struct {
	dir   string
	cause error
}

func (r failingSource) Read([]byte) (int, error) {
	paths, err := filepath.Glob(filepath.Join(r.dir, ".agr-*"))
	if err != nil || len(paths) != 1 {
		return 0, errors.New("missing temporary file")
	}
	if err := os.Rename(paths[0], filepath.Join(r.dir, "moved")); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Join(paths[0], "child"), 0700); err != nil {
		return 0, err
	}
	return 0, r.cause
}

func TestWritePreservesSourceError(t *testing.T) {
	dir := t.TempDir()
	g, err := Open([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	p, err := g.Resolve(filepath.Join(dir, "dest"))
	if err != nil {
		t.Fatal(err)
	}
	primary := errors.New("source interrupted")
	if _, err := p.Write(t.Context(), failingSource{dir, primary}, true); !errors.Is(err, primary) {
		t.Fatalf("cleanup masked source: %v", err)
	}
}

func TestPrepareWrite(t *testing.T) {
	var disabled *Guard
	disabled.Close()
	if _, err := disabled.Resolve("file"); err == nil || output.ClassifyError(err).Failure.Code != "LOCAL_FILE_ACCESS_DISABLED" {
		t.Fatal(err)
	}
	dir := t.TempDir()
	g, err := Open([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	resolve := func(name string) Path {
		t.Helper()
		p, err := g.Resolve(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file", "nested/file"} {
		p := resolve(name)
		target, err := p.PrepareWrite(false)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("other"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := target.Write(t.Context(), strings.NewReader("new")); !errors.Is(err, os.ErrExist) {
			t.Fatalf("late conflict: %v", err)
		}
		if err := target.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := p.PrepareWrite(false); !errors.Is(err, os.ErrExist) {
			t.Fatalf("early conflict: %v", err)
		}
		if b, err := p.Read(); err != nil || string(b) != "other" {
			t.Fatalf("existing file: %q %v", b, err)
		}
	}
	for _, name := range []string{"missing/dest", "file/dest"} {
		if _, err := resolve(name).PrepareWrite(true); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestPreparedWritePinsParent(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"first", "second"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(dir, "current")
	symlinkDir(t, "first", alias)
	g, err := Open([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	p, err := g.Resolve(filepath.Join(alias, "dest"))
	if err != nil {
		t.Fatal(err)
	}
	target, err := p.PrepareWrite(false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = target.Close() }()
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	symlinkDir(t, "second", alias)
	if _, err := target.Write(t.Context(), strings.NewReader("pinned")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "first", "dest")); err != nil || string(b) != "pinned" {
		t.Fatalf("pinned write: %q %v", b, err)
	}
	if files, err := os.ReadDir(filepath.Join(dir, "second")); err != nil || len(files) > 0 {
		t.Fatalf("redirected write: %v %v", files, err)
	}
}
