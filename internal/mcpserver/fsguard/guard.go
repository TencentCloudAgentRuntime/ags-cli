// Package fsguard confines local transfers to operator-trusted directory
// handles. Mount points inside these directories remain operator-controlled.
package fsguard

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

const (
	InlineLimit   = 2 << 20
	UploadLimit   = 32 << 20
	DownloadLimit = 64 << 20
)

type allowedDir struct {
	*os.Root
	configured string
}
type Guard struct{ roots []allowedDir }

func Open(paths []string) (*Guard, error) {
	g := &Guard{}
	for _, path := range paths {
		if err := g.add(path); err != nil {
			g.Close()
			return nil, fmt.Errorf("invalid --allow-dir: %w", err)
		}
	}
	return g, nil
}
func (g *Guard) add(path string) error {
	if path == "" {
		return errors.New("empty directory")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	info, err := os.Stat(real)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("expected a directory")
	}
	root, err := os.OpenRoot(real)
	if err != nil {
		return err
	}
	g.roots = append(g.roots, allowedDir{root, filepath.Clean(abs)})
	return nil
}
func (g *Guard) Close() {
	if g == nil {
		return
	}
	for _, root := range g.roots {
		_ = root.Close()
	}
}

type Path struct {
	root *os.Root
	name string
}

func (g *Guard) Resolve(path string) (Path, error) {
	if g == nil || len(g.roots) == 0 {
		return Path{}, output.NewError(failure.LocalFileAccessDisabled, "local file access is disabled", "Use inline transfer or start agr mcp serve with --allow-dir.")
	}
	_, leaf := filepath.Split(path)
	if leaf == "" || leaf == "." || strings.ContainsRune(path, 0) || strings.Contains(string(filepath.Separator)+filepath.FromSlash(path)+string(filepath.Separator), string(filepath.Separator)+".."+string(filepath.Separator)) {
		return Path{}, errors.New("invalid local_path")
	}
	if !filepath.IsAbs(path) {
		return Path{}, errors.New("use an absolute local_path within an allowed directory")
	}
	var best Path
	longest := 0
	for _, root := range g.roots {
		// Both spellings address the same pinned directory. Never resolve
		// caller-supplied symlinks outside the opened root.
		for _, prefix := range []string{root.configured, root.Name()} {
			rel, err := filepath.Rel(prefix, path)
			if err == nil && rel != "." && filepath.IsLocal(rel) && len(prefix) > longest {
				best = Path{root.Root, rel}
				longest = len(prefix)
			}
		}
	}
	if best.root == nil {
		return Path{}, errors.New("local_path is outside --allow-dir")
	}
	return best, nil
}

func (p Path) Read() (data []byte, err error) {
	// Stat filters devices before open. O_NONBLOCK and f.Stat protect against
	// a FIFO or another special file swapped in between the two operations.
	st, err := p.root.Stat(p.name)
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("expected a regular upload file")
	}
	f, err := p.root.OpenFile(p.name, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}()
	st, err = f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("expected a regular upload file")
	}
	if st.Size() > UploadLimit {
		return nil, TooLarge()
	}
	return ReadLimited(f, UploadLimit)
}

func ReadLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(data)) > limit {
		return nil, TooLarge()
	}
	return data, err
}
func TooLarge() error {
	return output.NewError(failure.OutputTooLarge, "response exceeds the transfer or execution limit", "Reduce the output or transfer a smaller file.")
}

// WriteTarget pins the destination directory across a remote download.
type WriteTarget struct {
	parent           *os.Root
	dest             string
	owned, overwrite bool
}

func (p Path) PrepareWrite(overwrite bool) (*WriteTarget, error) {
	target := &WriteTarget{parent: p.root, dest: filepath.Base(p.name), overwrite: overwrite}
	if dir := filepath.Dir(p.name); dir != "." {
		// OpenRoot can block opening a FIFO before it checks the file type.
		st, err := p.root.Stat(dir)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			return nil, errors.New("expected a directory for the download parent")
		}
		target.parent, err = p.root.OpenRoot(dir)
		if err != nil {
			return nil, err
		}
		target.owned = true
	}
	if !overwrite {
		// Fail before transferring bytes. Link still enforces this at commit.
		if _, err := target.parent.Lstat(target.dest); !errors.Is(err, os.ErrNotExist) {
			_ = target.Close()
			if err == nil {
				return nil, os.ErrExist
			}
			return nil, err
		}
	}
	return target, nil
}

func (t *WriteTarget) Close() error {
	if t.owned {
		return t.parent.Close()
	}
	return nil
}

func (p Path) Write(ctx context.Context, r io.Reader, overwrite bool) (n int64, err error) {
	target, err := p.PrepareWrite(overwrite)
	if err != nil {
		return 0, err
	}
	defer func() {
		if closeErr := target.Close(); err == nil {
			err = closeErr
		}
	}()
	return target.Write(ctx, r)
}

func (t *WriteTarget) Write(ctx context.Context, r io.Reader) (n int64, err error) {
	parent := t.parent
	tmp := ".agr-" + rand.Text()
	f, err := parent.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return 0, err
	}
	defer func() {
		// Rename consumes the temporary name. Link leaves it for us to remove.
		if cleanupErr := parent.Remove(tmp); err == nil && (!t.overwrite || !errors.Is(cleanupErr, os.ErrNotExist)) {
			err = cleanupErr
		}
	}()
	n, err = io.Copy(f, io.LimitReader(r, DownloadLimit+1))
	closeErr := f.Close()
	if err != nil {
		return 0, err
	}
	if n > DownloadLimit {
		return 0, TooLarge()
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if t.overwrite {
		err = parent.Rename(tmp, t.dest)
	} else {
		err = parent.Link(tmp, t.dest)
	}
	return n, err
}
