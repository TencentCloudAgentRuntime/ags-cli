package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

type failurePair struct{ command, code string }
type failureRun func(*testing.T) string

// A bulk delete can aggregate credential errors instead of propagating them.
func (lane declaredFailuresRuleLane) expected(c failureCatalogCommand) string {
	if lane.missingCredentials && !c.declares(lane.code) && c.declares("PARTIAL_DELETE_FAILED") {
		return "PARTIAL_DELETE_FAILED"
	}
	return lane.code
}

// A boundary covers exactly the Cartesian product of its named commands and
// codes. It never follows a package, an emitter count or future declarations.
type failureBoundary struct{ commands, codes, reason string }

var failureBoundaries = []failureBoundary{
	{"instance.mobile.connect", "TUNNEL_START_FAILED TUNNEL_EXITED TUNNEL_PROTOCOL_ERROR TUNNEL_READY_TIMEOUT", "child process startup and readiness protocol, exercised by TestDaemonFailureProcess"},
	{"instance.create instance.debug instance.resume tool.create tool.fork", "WAIT_FAILED WAIT_PREEMPTED WAIT_TIMEOUT", "resourcewait polling and competing lifecycle transitions"},
	{"deployment.delete instance.update tool.get tool.update", "WAIT_FAILED WAIT_TIMEOUT", "terminal status and deadline from the shared resource waiter"},
	{"instance.get", "WAIT_TIMEOUT", "requires a shortened polling deadline inside resourcewait"},
	{"instance.pause", "WAIT_FAILED WAIT_TIMEOUT", "terminal status and deadline from the shared resource waiter"},
	{"instance.create instance.debug instance.login instance.pause instance.resume instance.update", "INSTANCE_NOT_FOUND", "instance lookup, including post-mutation polling"},
	{"tool.create tool.fork tool.get tool.update", "TOOL_NOT_FOUND", "tool lookup or disappearance during polling"},
	{"instance.debug tool.create tool.fork", "CLIENT_TOKEN_CONFLICT", "control plane rejects a reused client token"},
	{"instance.lookup instance.snapshot.create tool.create tool.fork", "INTERNAL_ERROR", "malformed control-plane success response"},
	{"pre-cache-image-cleanup-policy.create pre-cache-image-cleanup-policy.delete pre-cache-image-cleanup-policy.list pre-cache-image-cleanup-policy.update", "INTERNAL_ERROR", "policy response shape or resource ID validation"},
	{"instance.file.download", "INVALID_LOCAL_PATH", "opening the destination after a successful remote download"},
}

// Additional local validation cases for codes shared by multiple commands.
var extraFailureArgs = map[failurePair][]string{
	{"api.call", "INVALID_REQUEST_JSON"}:                          {"Describe", "--request", "{"},
	{"api.call", "INVALID_REQUEST_INPUT"}:                         {"Describe", "--request", "@" + missingInputPath},
	{"credential.oauth2.complete", "INVALID_REQUEST_INPUT"}:       {"--session-uri", "s", "--user-id="},
	{"credential.secret.get", "INVALID_REQUEST_INPUT"}:            {"--credential-provider-id", "p", "--workload-identity-token", "t", "--scope="},
	{"credential.secret.delete", "INVALID_REQUEST_INPUT"}:         {"--credential-provider-id", "p", "--user-id", "u", "--scope="},
	{"credential.provider.update", "NO_UPDATE_FIELDS"}:            {"p"},
	{"deployment.proxy", "INVALID_ADDRESS"}:                       {"d", "8080", "--address", "1.2.3.999"},
	{"deployment.proxy", "INVALID_PORT"}:                          {"d", "99999"},
	{"instance.browser.vnc", "INVALID_PORT"}:                      {"i", "--port", "99999"},
	{"instance.mobile.connect", "INVALID_PORT"}:                   {"i", "--port", "99999"},
	{"instance.code.run", "CONFLICTING_INPUTS"}:                   {"i", "-c", "print(1)", "-f", missingInputPath},
	{"instance.create", "CONFLICTING_FLAGS"}:                      {"--tool-id", "id", "--tool-name", "name"},
	{"instance.debug", "CONFLICTING_FLAGS"}:                       {"--tool-id", "id", "--tool-name", "name"},
	{"instance.exec", "MISSING_INSTANCE"}:                         {"--", "true"},
	{"instance.exec", "CONFLICTING_FLAGS"}:                        {"--create-temp-instance", "--tool-id", "id", "--tool-name", "name", "--", "true"},
	{"instance.exec", "INVALID_CLEANUP"}:                          {"--create-temp-instance", "--tool-name", "name", "--cleanup", "bogus", "--", "true"},
	{"instance.exec", "NDJSON_REQUIRES_STREAM"}:                   {"i", "-o", "ndjson", "--", "true"},
	{"instance.exec", "STREAM_JSON_CONFLICT"}:                     {"i", "--stream", "-o", "json", "--", "true"},
	{"instance.snapshot.list", "INVALID_PAGINATION"}:              {"--limit", "101"},
	{"pre-cache-image-cleanup-policy.list", "CONFLICTING_FLAGS"}:  {"--filters", "[]", "--filter", "[]"},
	{"pre-cache-image-cleanup-policy.update", "INVALID_IDLE_TTL"}: {"p", "--idle-ttl", "0s"},
	{"pre-cache-image-task.get", "CONFLICTING_INPUTS"}:            {"--pre-cache-type", "image_volume", "--pre-cache-image-id", "p"},
	{"tool.list", "INVALID_PAGINATION"}:                           {"--limit", "-1"},
}

func failureTriggers(t *testing.T) map[failurePair]failureRun {
	t.Helper()
	runs := map[failurePair]failureRun{}
	add := func(pair failurePair, run failureRun) {
		if runs[pair] != nil {
			t.Fatalf("duplicate trigger for %v", pair)
		}
		runs[pair] = run
	}
	tables := []map[string]failureTrigger{stableFailureTriggers}
	if apimeta.ActiveChannel() == apimeta.Preview {
		tables = append(tables, previewFailureTriggerTable())
	}
	for _, table := range tables {
		for code, trigger := range table {
			add(failurePair{trigger.command, code}, trigger.run)
		}
	}
	local := func(pair failurePair, args []string, env []string) {
		add(pair, declaredFailureCLITrigger(pair.command, cliInvocation{args: commandArgs(pair.command, args...), env: env}).run)
	}
	if apimeta.ActiveChannel() == apimeta.Preview {
		for pair, args := range previewExtraFailureArgs {
			local(pair, args, fakeCloudCredentials)
		}
	}
	for pair, args := range extraFailureArgs {
		local(pair, args, fakeCloudCredentials)
	}
	for command, args := range map[string][]string{
		"credential.oauth2.acquire":  {"--workload-identity-token", "t", "--credential-provider-id", "p", "--flow", "AUTHORIZATION_CODE", "--custom-parameters"},
		"credential.provider.create": {"--name", "n", "--type", "AKSK", "--provider-config"},
		"credential.provider.update": {"p", "--provider-config"},
		"credential.secret.set":      {"--credential-provider-id", "p", "--user-id", "u", "--secret", "s", "--scope", "read", "--metadata"},
	} {
		local(failurePair{command, "INVALID_JSON_FLAG"}, append(slices.Clone(args), "{"), fakeCloudCredentials)
		local(failurePair{command, "INVALID_REQUEST_INPUT"}, append(slices.Clone(args), "@"+missingInputPath), fakeCloudCredentials)
	}
	for code, value := range map[string]string{"INVALID_JSON_FLAG": "{", "INVALID_REQUEST_INPUT": "@" + missingInputPath} {
		add(failurePair{"instance.debug", code}, func(t *testing.T) string { return runDebugInputFailure(t, value) })
	}
	local(failurePair{"init", "MISSING_CLOUD_CREDENTIALS"}, nil, nil)
	local(failurePair{"config.set", "CONFIG_INIT_FAILED"}, []string{"output", "json"}, []string{"HOME=", "USERPROFILE="})
	local(failurePair{"tool.delete", "PARTIAL_DELETE_FAILED"}, []string{"id", "--yes"}, nil)
	local(failurePair{"instance.exec", "REMOTE_COMMAND_FAILED"}, []string{execFixtureInstance, "-o", "json", "--", "false"}, append(slices.Clone(fakeCloudCredentials), execFailureFixtureEnv+"=override:17"))
	add(failurePair{"instance.mobile.adb", "NO_ACTIVE_TUNNEL"}, func(t *testing.T) string {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		return runObservedFailureCode(t, cliInvocation{args: commandArgs("instance.mobile.adb", "i", "--", "devices"), env: []string{"ADB_PATH=" + exe}})
	})
	return runs
}

func TestFailureLedger(t *testing.T) { testchannel.Both(t, testFailureLedger) }

func testFailureLedger(t *testing.T) {
	boundaries := failureBoundaries
	if apimeta.ActiveChannel() == apimeta.Preview {
		boundaries = slices.Concat(boundaries, previewFailureBoundaries)
	}
	if err := checkFailureLedger(loadFailureCatalog(t), failureTriggers(t), boundaries); err != nil {
		t.Fatal(err)
	}
}

func checkFailureLedger(catalog []failureCatalogCommand, triggers map[failurePair]failureRun, boundaries []failureBoundary) error {
	declared := map[failurePair]bool{}
	covered := map[failurePair]string{}
	for _, c := range catalog {
		for _, code := range c.Failures {
			declared[failurePair{c.Name, code}] = true
		}
		for _, lane := range declaredFailuresRuleLanes() {
			if lane.applies(c) {
				covered[failurePair{c.Name, lane.expected(c)}] = "surface rule"
			}
		}
	}
	for p, run := range triggers {
		if run == nil {
			return fmt.Errorf("missing trigger for %v", p)
		}
		covered[p] = "trigger"
	}
	for _, b := range boundaries {
		if strings.TrimSpace(b.reason) == "" {
			return fmt.Errorf("missing reason for %v", b)
		}
		for _, cmd := range strings.Fields(b.commands) {
			for _, code := range strings.Fields(b.codes) {
				p := failurePair{cmd, code}
				if prev := covered[p]; prev != "" {
					return fmt.Errorf("redundant boundary for %v, covered by %s", p, prev)
				}
				covered[p] = b.reason
			}
		}
	}
	for p := range declared {
		if covered[p] == "" {
			return fmt.Errorf("no trigger or documented boundary for %v", p)
		}
	}
	for p, why := range covered {
		if !declared[p] {
			return fmt.Errorf("stale %s for %v", why, p)
		}
	}
	return nil
}

func TestFailureLedgerRejectsMisattribution(t *testing.T) {
	catalog := slices.Clone(loadFailureCatalog(t))
	for i, c := range catalog {
		if c.Name == "config.path" {
			catalog[i].Failures = append(slices.Clone(c.Failures), "PORT_IN_USE")
		}
	}
	err := checkFailureLedger(catalog, failureTriggers(t), failureBoundaries)
	if err == nil || !strings.Contains(err.Error(), "config.path PORT_IN_USE") {
		t.Fatalf("expected rejection of misdeclared PORT_IN_USE, got %v", err)
	}
}

func TestRuntimeChannelFailures(t *testing.T) {
	for _, tc := range []struct {
		env  string
		args []string
		code string
		hint bool
	}{
		{"0", []string{"harness", "list"}, "INVALID_USAGE", true},
		{"0", []string{"volume", "list"}, "INVALID_USAGE", true},
		{"1", []string{"--preview=false", "model-provider", "list"}, "INVALID_USAGE", true},
		{"0", []string{"help", "harness", "web"}, "INVALID_USAGE", true},
		{"0", []string{"schema", "volume.list"}, "INVALID_USAGE", true},
		{"0", []string{"instance", "update", "ins-1", "--keepalive-configuration", "{}"}, "INVALID_USAGE", true},
		{"0", []string{"instance", "update", "ins-1", "--request", `{"AutoPause":false}`}, "INVALID_REQUEST_JSON", true},
		{"0", []string{"instance", "update", "ins-1", "--request", `{"FutureTypo":false}`}, "INVALID_REQUEST_JSON", false},
		{"0", []string{"tool", "fork", "sdt-1", "--auto-pause"}, "INVALID_USAGE", true},
		{"0", []string{"instance", "update", "ins-1", "--typo"}, "INVALID_USAGE", false},
		{"0", []string{"instance", "code", "run", "x", "-c", "--preview"}, "INVALID_USAGE", false},
		{"bogus", []string{"version"}, "INVALID_CONFIG", true},
		{"bogus", []string{"schema"}, "INVALID_CONFIG", true},
		{"bogus", []string{"--help"}, "INVALID_CONFIG", true},
		{"0", []string{"version", "--preview=bogus"}, "INVALID_USAGE", false},
	} {
		inv := cliInvocation{args: append(tc.args, "-o", "json"), env: []string{"AGR_PREVIEW=" + tc.env}}
		code, exit, stdout, stderr := runObservedFailureCapture(t, inv)
		var envelope struct{ Failure struct{ Hint string } }
		if err := json.Unmarshal([]byte(stdout), &envelope); err != nil || exit != 2 || code != tc.code || stderr != "" || strings.Contains(envelope.Failure.Hint, "AGR_PREVIEW=1") != tc.hint {
			t.Errorf("%v: exit=%d stdout=%s stderr=%s", inv.args, exit, stdout, stderr)
		}
	}
}
