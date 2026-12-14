// Package mobileadb wraps the local adb executable used by mobile sandbox
// commands. It validates the executable path and normalizes process exit codes.
package mobileadb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Require resolves the adb executable, preferring ADB_PATH when set. ADB_PATH is
// validated more strictly than PATH lookup because it is an explicit executable
// override supplied by the user or environment.
func Require() (string, error) {
	if p := os.Getenv("ADB_PATH"); p != "" {
		info, err := os.Lstat(p)
		if err != nil {
			return "", fmt.Errorf("ADB_PATH=%q not accessible: %w", p, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("ADB_PATH=%q is a symlink (not allowed for security)", p)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("ADB_PATH=%q is not a regular file", p)
		}
		if runtime.GOOS == "windows" {
			if !strings.HasSuffix(strings.ToLower(p), ".exe") {
				return "", fmt.Errorf("ADB_PATH=%q does not have .exe extension (required on Windows)", p)
			}
		} else if info.Mode()&0111 == 0 {
			return "", fmt.Errorf("ADB_PATH=%q is not executable", p)
		}
		return p, nil
	}

	path, err := exec.LookPath("adb")
	if err != nil {
		return "", processError("adb", fmt.Errorf("adb not found in PATH; install Android SDK Platform-Tools or set ADB_PATH: %w", err))
	}
	return path, nil
}

// Run executes adb with the caller’s output streams.
func Run(adbPath string, stdout, stderr io.Writer, args ...string) error {
	cmd := exec.Command(adbPath, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return processError(adbPath, cmd.Run())
}

// RunStreaming executes adb with caller-provided streams and returns adb's exit
// code as data instead of turning non-zero exits into Go errors.
func RunStreaming(adbPath string, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	return RunStreamingContext(context.Background(), adbPath, args, stdin, stdout, stderr)
}

// RunStreamingContext stops adb when the caller cancels the request.
func RunStreamingContext(ctx context.Context, adbPath string, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	cmd := exec.CommandContext(ctx, adbPath, args...)
	// Keep single-shot CLI invocations in the foreground terminal group
	// so interactive adb can read stdin and receive terminal signals.
	if ctx.Done() != nil {
		configureCancellation(cmd)
		cmd.WaitDelay = 250 * time.Millisecond
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode(), nil
		}
		return 0, processError(adbPath, err)
	}
	return 0, nil
}

const maxStreamBytes = 2 << 20

type cappedBuffer struct {
	data      []byte
	truncated bool
}

// Continue draining both pipes even when a long-running logcat fills the buffers.
func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := min(len(p), maxStreamBytes-len(b.data))
	b.data = append(b.data, p[:n]...)
	if n < len(p) {
		b.truncated = true
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	if b.truncated {
		const marker = "\n[truncated]"
		return string(b.data[:maxStreamBytes-len(marker)]) + marker
	}
	return string(b.data)
}

// RunBuffered executes adb with bounded output capture.
func RunBuffered(adbPath string, args ...string) (string, string, int, error) {
	return RunBufferedContext(context.Background(), adbPath, args...)
}

// RunBufferedContext captures up to 2 MiB per stream, marking truncated output.
func RunBufferedContext(ctx context.Context, adbPath string, args ...string) (string, string, int, error) {
	var stdout, stderr cappedBuffer
	code, err := RunStreamingContext(ctx, adbPath, args, nil, &stdout, &stderr)
	if err != nil {
		return "", "", 0, err
	}
	return stdout.String(), stderr.String(), code, nil
}

// ConnectWithRetry retries "adb connect" until adb reports a connected state or
// maxRetries is exhausted. Mobile tunnels may need a short warm-up after the
// tunnel daemon announces readiness.
func ConnectWithRetry(adbPath, addr string, maxRetries int, out io.Writer) error {
	var lastErr error
	for i := 0; i < maxRetries; i++ {
		if i > 0 {
			time.Sleep(500 * time.Millisecond)
		}
		raw, err := exec.Command(adbPath, "connect", addr).CombinedOutput()
		if err != nil {
			lastErr = processError(adbPath, err)
			continue
		}
		outStr := strings.TrimSpace(string(raw))
		fmt.Fprintln(out, outStr)
		if strings.Contains(outStr, "connected") {
			time.Sleep(2 * time.Second)
			return nil
		}
		lastErr = fmt.Errorf("adb connect: %s", outStr)
	}
	return fmt.Errorf("adb connect failed after %d attempts: %w", maxRetries, lastErr)
}

func processError(program string, err error) error {
	if err == nil {
		return nil
	}
	details := map[string]any{"Program": program, "Stage": "subprocess_start"}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		details["Stage"] = "subprocess_exit"
		details["ExitCode"] = exit.ExitCode()
	}
	return output.WithContext(err, details)
}
