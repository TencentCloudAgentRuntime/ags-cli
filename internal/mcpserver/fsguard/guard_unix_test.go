//go:build unix

package fsguard

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	g, err := Open([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	src, err := g.Resolve(fifo)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := g.Resolve(filepath.Join(fifo, "dest"))
	if err != nil {
		t.Fatal(err)
	}
	for name, op := range map[string]func() error{
		"root": func() error {
			guard, err := Open([]string{dir, fifo})
			if guard != nil {
				guard.Close()
			}
			return err
		},
		"read":         func() error { _, err := src.Read(); return err },
		"write parent": func() error { _, err := dst.Write(t.Context(), strings.NewReader("data"), false); return err },
	} {
		t.Run(name, func(t *testing.T) {
			done := make(chan error, 1)
			go func() { done <- op() }()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("accepted FIFO")
				}
			case <-time.After(time.Second):
				// Release a blocked reader before reporting the regression.
				if f, err := os.OpenFile(fifo, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
					_ = f.Close()
				}
				t.Fatal("blocked on FIFO")
			}
		})
	}
}
