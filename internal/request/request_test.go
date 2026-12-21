package request

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func errorCode(err error) string {
	if err == nil {
		return ""
	}
	var cli *output.CLIError
	if errors.As(err, &cli) && cli.Failure != nil {
		return cli.Failure.Code
	}
	return ""
}

func TestParseFlagAcceptsObject(t *testing.T) {
	got, err := ParseFlag(`{"Limit":1}`, nil)
	if err != nil {
		t.Fatalf("ParseFlag error: %v", err)
	}
	if got["Limit"] != json.Number("1") {
		t.Fatalf("Limit=%v", got["Limit"])
	}
}

func TestParseFlagRejectsArray(t *testing.T) {
	_, err := ParseFlag(`[1]`, nil)
	if code := errorCode(err); code != "INVALID_REQUEST_JSON" {
		t.Fatalf("code=%s err=%v", code, err)
	}
}

func TestValidatePayloadRejectsEmpty(t *testing.T) {
	err := ValidatePayload("instance.list", nil)
	if code := errorCode(err); code != "INVALID_REQUEST_JSON" {
		t.Fatalf("code=%s err=%v", code, err)
	}
}

func TestMergePositionalAddsField(t *testing.T) {
	raw, err := MergePositional(`{"Timeout":"5m"}`, "InstanceId", "ins-1", nil)
	if err != nil {
		t.Fatalf("MergePositional error: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["InstanceId"] != "ins-1" || got["Timeout"] != "5m" {
		t.Fatalf("merged=%v", got)
	}
}

func TestMergePositionalRejectsMismatch(t *testing.T) {
	_, err := MergePositional(`{"InstanceId":"ins-other"}`, "InstanceId", "ins-1", nil)
	if code := errorCode(err); code != "REQUEST_ARG_CONFLICT" {
		t.Fatalf("code=%s err=%v", code, err)
	}
}

func TestMissingRequestRetainsCause(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	_, err := ReadFlagFrom("@"+path, nil)
	got := output.ClassifyError(err)
	if got == nil || got.Failure.Code != "INVALID_REQUEST_INPUT" || got.ExitCode != 2 || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected INVALID_REQUEST_INPUT (exit 2) wrapping os.ErrNotExist, got %#v", got)
	}
	failure := got.Failure
	if failure.Details["Path"] != path || failure.Details["Field"] != "request" || failure.Details["Stage"] != "request_input" ||
		!strings.HasPrefix(failure.Message, "failed to read request file "+path+": ") ||
		failure.Hint != "Check that the request file exists and is readable." {
		t.Fatalf("lost --request context: %+v", failure)
	}
}

func TestJSONFlagMissingFileReportsFlagAndRetainsCause(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	var target []map[string]any
	err := ParseJSONFlagValue("custom-parameters", "@"+path, nil, &target)
	got := output.ClassifyError(err)
	if got == nil || got.Failure.Code != "INVALID_REQUEST_INPUT" || got.ExitCode != 2 || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected INVALID_REQUEST_INPUT (exit 2) wrapping os.ErrNotExist, got %#v", got)
	}
	failure := got.Failure
	if failure.Details["Field"] != "custom-parameters" || failure.Details["Path"] != path || failure.Details["Stage"] != "request_input" ||
		!strings.HasPrefix(failure.Message, "failed to read --custom-parameters file "+path+": ") ||
		failure.Hint != "Check that the --custom-parameters file exists and is readable." {
		t.Fatalf("lost --custom-parameters context: %+v", failure)
	}
}

func TestReadFlagFromStdinErrors(t *testing.T) {
	cause := errors.New("read failed")
	for _, tc := range []struct {
		name, flag, message, hint string
		reader                    io.Reader
		cause                     error
	}{
		{"request unavailable", "request", "stdin is not available for --request", "Provide valid JSON via stdin, an inline string, or @file.", nil, nil},
		{"request read failed", "request", "failed to read request from stdin: read failed", "Provide valid JSON via stdin, an inline string, or @file.", iotest.ErrReader(cause), cause},
		{"JSON flag unavailable", "metadata", "stdin is not available for --metadata", "Provide valid JSON for --metadata via stdin, an inline string, or @file.", nil, nil},
		{"JSON flag read failed", "provider-config", "failed to read --provider-config from stdin: read failed", "Provide valid JSON for --provider-config via stdin, an inline string, or @file.", iotest.ErrReader(cause), cause},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readFlagFrom(tc.flag, "-", tc.reader)
			got := output.ClassifyError(err)
			if got == nil || got.Failure.Code != "INVALID_REQUEST_INPUT" || got.ExitCode != 2 {
				t.Fatalf("expected INVALID_REQUEST_INPUT (exit 2), got %#v", got)
			}
			if !errors.Is(errors.Unwrap(err), tc.cause) {
				t.Errorf("expected cause %v, got %v", tc.cause, errors.Unwrap(err))
			}
			failure := got.Failure
			if failure.Details["Field"] != tc.flag || failure.Details["Path"] != "stdin" || failure.Details["Stage"] != "request_input" ||
				failure.Message != tc.message || failure.Hint != tc.hint {
				t.Errorf("lost --%s context: %+v", tc.flag, failure)
			}
		})
	}
}
