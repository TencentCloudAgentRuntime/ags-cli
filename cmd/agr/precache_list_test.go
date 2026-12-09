//go:build !preview

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestPreCacheListStableSchemaAndHelp(t *testing.T) {
	const id = "pre-cache-image-task.list"
	list := schemaForCommand(t, id)
	for field, flag := range map[string]string{"Offset": "offset", "Limit": "limit"} {
		if _, ok := list.RequestSchema[field]; ok {
			t.Errorf("stable request schema exposes %s", field)
		}
		if _, ok := list.Flags[flag]; ok {
			t.Errorf("stable flag schema exposes --%s", flag)
		}
	}
	if slices.Contains(list.Failures, "INVALID_PAGINATION") {
		t.Fatal("stable schema exposes INVALID_PAGINATION")
	}
	cmd, ok := findCobraCommand(contractRoot(), id)
	if !ok {
		t.Fatal("stable list command missing")
	}
	help := commandHelp(t, cmd)
	for _, flag := range []string{"--offset", "--limit"} {
		if strings.Contains(help, flag) {
			t.Errorf("stable help exposes %s", flag)
		}
	}
	for _, want := range []string{"--max-results", "--next-token", "left-prefix", "pre-cache-image-repository-id", "first page"} {
		if !strings.Contains(help, want) {
			t.Errorf("stable help omits %q", want)
		}
	}
}

func TestPreCacheListStableRejectsStandardPaginationBeforeHTTP(t *testing.T) {
	for field, request := range map[string]string{"Offset": `{"Offset":0}`, "Limit": `{"Limit":10}`} {
		t.Run(field, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()
			out, stderr, err := runSnapshotCLI(t, server, "", "pre-cache-image-task", "list", "--request", request)
			var envelope output.Envelope
			if calls.Load() != 0 || exitCodeOf(err) != output.ExitUsage || json.Unmarshal(out, &envelope) != nil ||
				envelope.Failure == nil || envelope.Failure.Code != "INVALID_REQUEST_JSON" ||
				envelope.Failure.Kind != output.KindUsage || !strings.Contains(envelope.Failure.Message, field) {
				t.Fatalf("expected local contract rejection, calls=%d, err=%v\nstdout=%s\nstderr=%s", calls.Load(), err, out, stderr)
			}
		})
	}
}
