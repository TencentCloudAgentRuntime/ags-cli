package harness

import (
	"context"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
)

func TestDeleteWithTTYAndMissingStream(t *testing.T) {
	apimeta.UseChannel(t, apimeta.Preview)
	for _, source := range []string{"missing", "request", "deps"} {
		t.Run(source, func(t *testing.T) {
			calls := 0
			plane := &webPlane{beforeRead: func(context.Context, string) error {
				calls++
				return nil
			}}
			deps := command.Deps{IO: &iostreams.IOStreams{}, ControlPlane: plane}
			deps.IO.SetStdinTTY(true)
			req := command.Request{ArgValues: map[string]string{"harness-id": "hns-test"}}
			if source == "request" {
				req.Stdin = strings.NewReader("n\n")
			}
			if source == "deps" {
				deps.Stdin = strings.NewReader("n\n")
			}
			rt, err := deleteDef().Build(deps)
			if err != nil {
				t.Fatal(err)
			}
			result, err := rt.Handler.Run(t.Context(), req)
			if err != nil || result == nil || result.Data.(map[string]any)["Cancelled"] != true {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if source == "missing" && calls != 0 || source != "missing" && calls != 1 {
				t.Fatalf("unexpected DescribeHarness calls: %d", calls)
			}
		})
	}
}
