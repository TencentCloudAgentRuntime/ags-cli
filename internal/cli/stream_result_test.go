package cli

import (
	"errors"
	"testing"

	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestStreamDoneSkipsEnvelope(t *testing.T) {
	for _, format := range []string{"text", "ndjson", "json"} {
		t.Run(format, func(t *testing.T) {
			_, out, errOut := installRegistrySpinnerGlobals(t)
			outputFmt = format
			cause := errors.New("connection failed")
			run := Wrap("instance.exec", func(*cobra.Command, []string) (*CmdResult, error) {
				return FromCommandResult(&command.Result{StreamDone: true, ExitCode: 1, Failure: output.RemoteCommandFailure(), Cause: cause}), nil
			})
			err := run(&cobra.Command{}, nil)
			var written *envelopeAlreadyWritten
			if !errors.As(err, &written) || written.code != 1 || !errors.Is(err, cause) || out.Len() != 0 || errOut.Len() != 0 {
				t.Fatalf("err=%v stdout=%q stderr=%q", err, out, errOut)
			}
		})
	}
}

func TestCLIPreservesPartialDeleteStatus(t *testing.T) {
	env := buildEnvelope("instance.delete", &CmdResult{Data: []string{"ins-1"}, ExitCode: output.ExitPartialSuccess, Failure: &output.Failure{Kind: output.KindPartialSuccess, Code: "PARTIAL_DELETE_FAILED"}}, 0)
	if env.Status != "partial" || env.Failure == nil || env.Failure.Code != "PARTIAL_DELETE_FAILED" {
		t.Fatalf("partial delete: %+v", env)
	}
}
