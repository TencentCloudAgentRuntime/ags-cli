package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

var (
	binaryOnce sync.Once
	binaryPath string
	binaryDir  string
	buildErr   error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if binaryDir != "" {
		_ = os.RemoveAll(binaryDir)
	}
	os.Exit(code)
}

func testBinary(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the CLI")
	}
	binaryOnce.Do(func() {
		root, err := filepath.Abs("../..")
		if err != nil {
			buildErr = err
			return
		}
		dir, err := os.MkdirTemp("", "agr-registry-*")
		if err != nil {
			buildErr = err
			return
		}
		binaryDir = dir
		bin := filepath.Join(dir, "agr")
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		build := exec.Command("go", "build", "-buildvcs=false", "-o", bin, "./cmd/agr")
		build.Dir = root
		build.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off")
		if combined, err := build.CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("%w\n%s", err, combined)
			return
		}
		binaryPath = bin
	})
	if buildErr != nil {
		t.Fatalf("build agr: %v", buildErr)
	}
	return binaryPath
}

func decodeJSON(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode %v: %s", err, raw)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		t.Fatalf("trailing JSON after document: %v", err)
	}
	return out
}
