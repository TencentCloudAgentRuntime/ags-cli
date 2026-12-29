package apicli

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestParseTags(t *testing.T) {
	if !slices.Equal(TagFailureCodes(), []string{"DUPLICATE_TAG", "INVALID_TAG"}) {
		t.Fatalf("tag failures = %v", TagFailureCodes())
	}
	got, err := ParseTags("tags", []string{" team = runtime=2026 ", "empty=", "Team=other"})
	want := []map[string]any{{"Key": "team", "Value": " runtime=2026 "}, {"Key": "empty", "Value": ""}, {"Key": "Team", "Value": "other"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("tags = %#v, %v, want %#v", got, err, want)
	}
	for _, values := range [][]string{{"k=v", " k =2"}, {"a=1", "a=1"}} {
		got, err := ParseTags("labels", values)
		checkPairFailure(t, got, err, "DUPLICATE_TAG")
	}
}

func TestParseFilters(t *testing.T) {
	if !slices.Equal(FilterFailureCodes(), []string{"INVALID_FILTER"}) {
		t.Fatalf("filter failures = %v", FilterFailureCodes())
	}
	got, err := ParseFilters("filter", []string{"tag:env=", " k =a=b", "k= b "})
	want := []map[string]any{
		{"Name": "tag:env", "Values": []string{""}},
		{"Name": "k", "Values": []string{"a=b"}},
		{"Name": "k", "Values": []string{" b "}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("filters = %#v, %v, want %#v", got, err, want)
	}
}

func TestMalformedPairsRejectWholeList(t *testing.T) {
	for _, values := range [][]string{nil, {}, {""}, {"  \t"}, {"missing"}, {"=x"}, {"  =x"}, {"", "k=v"}, {"k=v", " "}, {"", ""}, {"k=v", "missing"}} {
		t.Run(strings.Join(values, ","), func(t *testing.T) {
			got, err := ParseTags("labels", values)
			checkPairFailure(t, got, err, "INVALID_TAG")
			got, err = ParseFilters("labels", values)
			checkPairFailure(t, got, err, "INVALID_FILTER")
		})
	}
}

func checkPairFailure(t *testing.T, got []map[string]any, err error, code string) {
	t.Helper()
	var usage *output.CLIError
	if got != nil || !errors.As(err, &usage) || usage.ExitCode != output.ExitUsage ||
		usage.Failure.Code != code || !strings.Contains(usage.Failure.Message, "--labels") {
		t.Fatalf("got %#v, %v, want no partial result and %s for --labels", got, err, code)
	}
}

func TestPairErrorContext(t *testing.T) {
	for _, tc := range []struct {
		parse  func(string, []string) ([]map[string]any, error)
		flag   string
		values []string
		want   string
	}{
		{ParseTags, "labels", nil, "--labels requires key=value with a non-empty key"},
		{ParseTags, "labels", []string{"valid=a", "novalue"}, `--labels "novalue" must be key=value with a non-empty key`},
		{ParseFilters, "filter", nil, "--filter requires name=value with a non-empty name"},
		{ParseFilters, "filter", []string{"valid=a", "novalue"}, `--filter "novalue" must be name=value with a non-empty name`},
	} {
		_, err := tc.parse(tc.flag, tc.values)
		var usage *output.CLIError
		if !errors.As(err, &usage) || usage.Failure.Message != tc.want {
			t.Errorf("values=%q: got %v, want %q", tc.values, err, tc.want)
		}
	}
}
