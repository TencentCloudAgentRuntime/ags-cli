package output

import (
	"bytes"
	"slices"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
)

func TestFinalizeEnvelope(t *testing.T) {
	apimeta.UseChannel(t, apimeta.Preview)
	old := FailureCheckForTest
	t.Cleanup(func() { FailureCheckForTest = old })
	checks := 0
	env := NewFailedEnvelope("probe", &Failure{Code: "INTERNAL_ERROR"}, "cloud", 0)
	FailureCheckForTest = func(id string, f *Failure) {
		if id != "probe" || f != env.Failure {
			t.Fatal("wrong strict check inputs")
		}
		checks++
	}
	FinalizeEnvelope(env)
	if checks != 1 || env.Meta.Channel != "preview" || !slices.Equal(env.Warnings, []string{PreviewNotice}) {
		t.Fatalf("unfinalized: %+v", env)
	}
	var buf bytes.Buffer
	if err := RenderEnvelope(&buf, env, ".Data"); err != nil || checks != 2 || len(env.Warnings) != 1 || buf.String() != "null\n" {
		t.Fatalf("render: checks=%d, %v, %s", checks, err, &buf)
	}
}
