package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/tunnelstore"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func mobileADBFailureInvocation(t *testing.T, format string, exit int) cliInvocation {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb uses a Unix shell script")
	}
	const instance = "ins-adb-failure-fixture"
	home := t.TempDir()
	storeDir := filepath.Join(home, ".agr")
	if err := os.Mkdir(storeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	entries, err := json.Marshal(map[string]tunnelstore.TunnelEntry{
		instance: {PID: os.Getpid(), Port: 15555},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, "tunnels.json"), entries, 0o600); err != nil {
		t.Fatal(err)
	}
	adb := filepath.Join(home, "adb")
	script := fmt.Sprintf("#!/bin/sh\nprintf 'adb stdout: %%s\\n' \"$*\"\nprintf 'adb stderr\\n' >&2\nexit %d\n", exit)
	if err := os.WriteFile(adb, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return cliInvocation{
		args: commandArgs("instance.mobile.adb", instance, "-o", format, "--", "shell", "false"),
		env:  []string{"ADB_PATH=" + adb},
		home: &home,
	}
}

func TestMobileADBRemoteFailure(t *testing.T) {
	const wantStdout = "adb stdout: -s 127.0.0.1:15555 shell false\n"
	const wantStderr = "adb stderr\n"
	for _, wantExit := range []int{1, 17} {
		for _, format := range []string{"text", "json"} {
			t.Run(fmt.Sprintf("%s/exit-%d", format, wantExit), func(t *testing.T) {
				exit, stdout, stderr := runObservedCLICapture(t, mobileADBFailureInvocation(t, format, wantExit))
				if exit != wantExit {
					t.Fatalf("exit=%d stdout=%q stderr=%q, want exit %d", exit, stdout, stderr, wantExit)
				}
				if format == "text" {
					if stdout != wantStdout || stderr != wantStderr {
						t.Fatalf("stdout=%q stderr=%q, want only the adb process output", stdout, stderr)
					}
					return
				}
				var envelope struct {
					Command string
					Status  string
					Data    struct {
						Stdout   string
						Stderr   string
						ExitCode int
					}
					Failure *output.Failure
				}
				if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
					t.Fatalf("decode adb output: %v (stdout=%q, stderr=%q)", err, stdout, stderr)
				}
				if stderr != "" || envelope.Command != "instance.mobile.adb" || envelope.Status != "failed" ||
					envelope.Data.ExitCode != wantExit || envelope.Data.Stdout != wantStdout || envelope.Data.Stderr != wantStderr ||
					envelope.Failure == nil || envelope.Failure.Code != "REMOTE_COMMAND_FAILED" {
					t.Fatalf("stdout=%q stderr=%q, want a failed adb envelope preserving process output and exit code", stdout, stderr)
				}
			})
		}
	}
}
