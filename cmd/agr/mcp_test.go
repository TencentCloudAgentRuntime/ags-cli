package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMCPStdio(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "agr.exe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	for _, source := range []string{"env", "file", "preview", "adb"} {
		t.Run(source, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "config.toml")
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "--config", path, "mcp", "--read-only")
			cmd.Env = append(isolatedCharacterizationEnv(), "HOME="+home, "USERPROFILE="+home)
			config := ""
			switch source {
			case "adb":
				if runtime.GOOS == "windows" {
					t.Skip("requires a POSIX shell fixture")
				}
				cmd.Args = cmd.Args[:len(cmd.Args)-1]
				adb := filepath.Join(home, "adb")
				if err := os.WriteFile(adb, []byte("#!/bin/sh\necho ready > \"$HOME/started\"\nsleep 2\necho done\n"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(home, ".agr"), 0700); err != nil {
					t.Fatal(err)
				}
				entries := fmt.Sprintf(`{"ins-adb":{"pid":%d,"port":5555}}`, os.Getpid())
				if err := os.WriteFile(filepath.Join(home, ".agr", "tunnels.json"), []byte(entries), 0600); err != nil {
					t.Fatal(err)
				}
				cmd.Env = append(cmd.Env, "ADB_PATH="+adb)
			case "file":
				config = "output = \"json\"\n"
			case "env":
				cmd.Env = append(cmd.Env, "AGR_OUTPUT=json")
			case "preview":
				cmd.Env = append(cmd.Env, "AGR_UNSTABLE_PREVIEW=1", "AGR_DEBUG=1")
			}
			if err := os.WriteFile(path, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = in.Close()
				if t.Failed() {
					cancel()
				}
				if err := cmd.Wait(); err != nil {
					t.Errorf("server: %v %s", err, stderr.String())
				}
			}()
			scanner := bufio.NewScanner(out)
			send := func(id int, method, params string) {
				t.Helper()
				if _, err := fmt.Fprintf(in, `{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`+"\n", id, method, params); err != nil {
					t.Fatal(err)
				}
			}
			receive := func(id int) string {
				t.Helper()
				if !scanner.Scan() {
					t.Fatalf("missing response %d: %v", id, scanner.Err())
				}
				var frame struct {
					JSONRPC string          `json:"jsonrpc"`
					ID      int             `json:"id"`
					Result  json.RawMessage `json:"result"`
				}
				if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil || frame.JSONRPC != "2.0" || frame.ID != id || frame.Result == nil {
					t.Fatalf("invalid response %d: %s (%v)", id, scanner.Text(), err)
				}
				return string(frame.Result)
			}
			rpc := func(id int, method, params string) string {
				t.Helper()
				send(id, method, params)
				return receive(id)
			}
			init := rpc(1, "initialize", `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"agr-test","version":"1"}}`)
			if !strings.Contains(init, `"name":"agr"`) {
				t.Fatal(init)
			}
			if _, err := fmt.Fprintln(in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); err != nil {
				t.Fatal(err)
			}
			if list := rpc(2, "tools/list", "{}"); !strings.Contains(list, "agr_run") {
				t.Fatal(list)
			}
			version := rpc(3, "tools/call", `{"name":"agr_run","arguments":{"command":"version"}}`)
			if !strings.Contains(version, `"Status":"succeeded"`) || strings.Contains(version, `"Channel":"preview"`) != (source == "preview") {
				t.Fatal(version)
			}
			if source == "adb" {
				send(4, "tools/call", `{"name":"agr_run","arguments":{"command":"instance.mobile.adb","args":["ins-adb","--","logcat"]}}`)
				for {
					if _, err := os.Stat(filepath.Join(home, "started")); err == nil {
						break
					}
					select {
					case <-ctx.Done():
						t.Fatal("adb did not start")
					case <-time.After(5 * time.Millisecond):
					}
				}
				start := time.Now()
				if _, err := fmt.Fprintln(in, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":4,"reason":"test"}}`); err != nil {
					t.Fatal(err)
				}
				result := receive(4)
				if elapsed := time.Since(start); elapsed >= 900*time.Millisecond || !strings.Contains(result, `"isError":true`) || !strings.Contains(result, `"Code":"CANCELED"`) {
					t.Fatalf("cancellation took %v: %s", elapsed, result)
				}
				if again := rpc(5, "tools/call", `{"name":"agr_run","arguments":{"command":"version"}}`); !strings.Contains(again, `"Status":"succeeded"`) {
					t.Fatal(again)
				}
			} else {
				blocked := rpc(4, "tools/call", `{"name":"agr_run","arguments":{"command":"instance.create"}}`)
				if !strings.Contains(blocked, `"isError":true`) || !strings.Contains(blocked, "MCP_COMMAND_BLOCKED") {
					t.Fatal(blocked)
				}
			}
			if err := in.Close(); err != nil {
				t.Fatal(err)
			}
			if scanner.Scan() || scanner.Err() != nil {
				t.Fatalf("unexpected stdout after shutdown: %q (%v)", scanner.Text(), scanner.Err())
			}
		})
	}
	for _, format := range []string{"json", "ndjson"} {
		cmd := exec.CommandContext(t.Context(), binary, "mcp", "-o", format)
		cmd.Env = append(isolatedCharacterizationEnv(), "HOME="+t.TempDir(), "USERPROFILE="+t.TempDir())
		out, err := cmd.CombinedOutput()
		if err == nil || cmd.ProcessState.ExitCode() != 2 || !bytes.Contains(out, []byte("UNSUPPORTED_OUTPUT")) {
			t.Errorf("%s: %v %s", format, err, out)
		}
	}
}
