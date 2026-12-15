package mobileadb

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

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

func TestRunBufferedPreservesLargeJSON(t *testing.T) {
	wantOut := `{"stdout":"` + strings.Repeat("a", 2<<20) + `"}`
	wantErr := `{"stderr":"` + strings.Repeat("b", 2<<20) + `"}`
	if os.Getenv("AGR_ADB_OUTPUT_HELPER") == "1" {
		_, _ = io.WriteString(os.Stdout, wantOut)
		_, _ = io.WriteString(os.Stderr, wantErr)
		os.Exit(17)
	}
	t.Setenv("AGR_ADB_OUTPUT_HELPER", "1")
	stdout, stderr, code, err := RunBuffered(os.Args[0], "-test.run=^TestRunBufferedPreservesLargeJSON$")
	if err != nil || code != 17 {
		t.Fatalf("code=%d, err=%v", code, err)
	}
	for _, stream := range []struct{ name, got, want string }{
		{"stdout", stdout, wantOut},
		{"stderr", stderr, wantErr},
	} {
		if stream.got != stream.want || !json.Valid([]byte(stream.got)) {
			t.Errorf("%s: got %d bytes, want %d bytes of intact JSON", stream.name, len(stream.got), len(stream.want))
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
