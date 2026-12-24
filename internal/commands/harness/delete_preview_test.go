package harness

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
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

type deletePlane struct {
	deploymentID string
	deleted      bool
}

func (p *deletePlane) Call(_ context.Context, action string, _ map[string]any) (apivalue.Object, error) {
	switch action {
	case "DescribeHarness":
		if p.deleted {
			return nil, output.NewCLIError(&output.Failure{Code: "ResourceNotFound", Kind: output.KindNotFound})
		}
		return apivalue.Object{"Harness": map[string]any{"ResourceInfo": map[string]any{"DeploymentId": p.deploymentID}}}, nil
	case "DeleteHarness":
		p.deleted = true
		return apivalue.Object{"RequestId": "req-delete"}, nil
	default:
		panic("unexpected action " + action)
	}
}

func TestDeleteEffects(t *testing.T) {
	apimeta.UseChannel(t, apimeta.Preview)
	for _, tc := range []struct {
		wait                 bool
		deploymentID, status string
	}{
		{false, "", "DELETING"},
		{false, "dpl-test", "DELETING"},
		{true, "dpl-test", "DELETED"},
	} {
		plane := &deletePlane{deploymentID: tc.deploymentID}
		rt, err := deleteDef().Build(command.Deps{ControlPlane: plane})
		if err != nil {
			t.Fatal(err)
		}
		result, err := rt.Handler.Run(t.Context(), command.Request{
			ArgValues: map[string]string{"harness-id": "hns-test"},
			Flags:     map[string]command.FlagValue{"yes": {Bool: true, Changed: true}, "wait": {Bool: tc.wait}},
		})
		if err != nil {
			t.Fatal(err)
		}
		want := []output.Effect{{Kind: "delete", Resource: "harness", Id: "hns-test"}}
		if tc.deploymentID != "" {
			want = append(want, output.Effect{Kind: "delete", Resource: "deployment", Id: tc.deploymentID})
		}
		if !plane.deleted || result.Data.(map[string]any)["Status"] != tc.status || !slices.Equal(result.Effects, want) {
			t.Fatalf("%+v: data=%v effects=%+v", tc, result.Data, result.Effects)
		}
	}
}
