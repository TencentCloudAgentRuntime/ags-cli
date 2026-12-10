//go:build !preview

package list

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestListStableRejectsStandardPagination(t *testing.T) {
	module := Module()
	if supportsOffsetPagination(APIDescriptor()) || slices.Contains(module.Descriptor.Spec.Failures, "INVALID_PAGINATION") {
		t.Fatal("stable descriptor advertises standard pagination")
	}
	for field, raw := range map[string]string{"Offset": `{"Offset":0}`, "Limit": `{"Limit":10}`} {
		t.Run(field, func(t *testing.T) {
			calls := 0
			runtime, err := module.Build(command.Deps{ControlPlane: &controlplane.SDK{
				RawSender: func(context.Context, string, string, []byte) ([]byte, error) {
					calls++
					return nil, errors.New("unexpected API call")
				},
			}})
			if err != nil {
				t.Fatal(err)
			}
			_, err = runtime.Handler.Run(t.Context(), jsonRequest(raw))
			var failure *output.CLIError
			if calls != 0 || !errors.As(err, &failure) || failure.ExitCode != output.ExitUsage ||
				failure.Failure.Code != "INVALID_REQUEST_JSON" || !strings.Contains(failure.Failure.Message, field) {
				t.Fatalf("expected contract rejection of %s, calls=%d, err=%v", field, calls, err)
			}
		})
	}
}
