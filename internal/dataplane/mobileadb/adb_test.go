package mobileadb

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestMissingExecutableContext(t *testing.T) {
	path := t.TempDir() + "/missing-adb"
	_, _, _, err := RunBuffered(path, "argument-must-not-appear")
	failure := output.ClassifyError(err)
	if !errors.Is(failure, os.ErrNotExist) || failure.Failure.Details["Program"] != path || failure.Failure.Details["Stage"] != "subprocess_start" {
		t.Fatalf("missing process context: %#v", failure)
	}
}

func TestNonzeroExitRemainsBusinessData(t *testing.T) {
	if os.Getenv("AGR_ADB_EXIT_HELPER") == "1" {
		os.Exit(17)
	}
	t.Setenv("AGR_ADB_EXIT_HELPER", "1")
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestNonzeroExitRemainsBusinessData$"}
	_, _, code, err := RunBuffered(program, args...)
	if err != nil || code != 17 {
		t.Fatalf("buffered: code=%d err=%v", code, err)
	}
	code, err = RunStreaming(program, args, nil, io.Discard, io.Discard)
	if err != nil || code != 17 {
		t.Fatalf("streaming: code=%d err=%v", code, err)
	}
}

func TestBoundedCapture(t *testing.T) {
	if os.Getenv("AGR_ADB_OUTPUT_HELPER") == "1" {
		_, _ = io.WriteString(os.Stdout, strings.Repeat("a", maxStreamBytes+1))
		_, _ = io.WriteString(os.Stderr, strings.Repeat("b", maxStreamBytes+65536))
		os.Exit(17)
	}
	t.Setenv("AGR_ADB_OUTPUT_HELPER", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stdout, stderr, code, err := RunBufferedContext(ctx, os.Args[0], "-test.run=^TestBoundedCapture$")
	if err != nil || code != 17 {
		t.Fatalf("code=%d, err=%v", code, err)
	}
	for prefix, stream := range map[string]string{"a": stdout, "b": stderr} {
		if len(stream) != maxStreamBytes || !strings.HasPrefix(stream, prefix) || !strings.HasSuffix(stream, "\n[truncated]") {
			t.Errorf("unexpected %s stream (%d bytes)", prefix, len(stream))
		}
	}
}

func TestStreamingCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := RunStreamingContext(ctx, os.Args[0], nil, nil, io.Discard, io.Discard)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
