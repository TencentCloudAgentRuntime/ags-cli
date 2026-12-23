package mcpserver

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
)

func TestBlockedStdout(t *testing.T) {
	if os.Getenv("AGR_TEST_BLOCKED_STDOUT") == "1" {
		reg, err := commands.Registry()
		if err != nil {
			t.Fatal(err)
		}
		if err := ServeStdio(t.Context(), reg, Options{Version: "test"}); err != nil {
			os.Exit(1) // Protocol errors terminate the session.
		}
		os.Exit(0)
	}
	for _, tc := range []struct{ name, input string }{
		{"eof", ""},
		{"batch", `[{"jsonrpc":"2.0","id":3,"method":"tools/list"}]` + "\n" + `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`},
		{"invalid_message", `{}`},
		{"invalid_with_trailing_input", "{}\n{}"},
		{"invalid_batch", `[{}]`},
		{"syntax_error", `{]`},
	} {
		t.Run(tc.name, func(t *testing.T) { checkBlockedStdout(t, tc.input) })
	}
}

func checkBlockedStdout(t *testing.T, input string) {
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestBlockedStdout$")
	cmd.Env = append(os.Environ(), "AGR_TEST_BLOCKED_STDOUT=1", "GORACE=atexit_sleep_ms=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	fd := out.(*os.File).Fd()
	if _, err := unix.FcntlInt(fd, unix.F_SETPIPE_SZ, 4096); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	send := func(frame string) {
		t.Helper()
		if _, err := io.WriteString(in, frame+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.Contains(line, "2025-11-25") {
		t.Fatalf("handshake: %s %v", line, err)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	for deadline := time.Now().Add(5 * time.Second); ; {
		n, err := unix.IoctlGetInt(int(fd), unix.TIOCINQ)
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("pipe not full: %d, %v", n, err)
		}
		if n == 4096 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if input != "" {
		send(input)
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		wantExit := 0
		if input != "" {
			wantExit = 1
		}
		if cmd.ProcessState.ExitCode() != wantExit || stderr.Len() != 0 {
			t.Fatalf("unexpected exit: %v %s", err, stderr.String())
		}
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("stalled shutdown: %v", <-done)
	}
}
