package deploymentview

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
)

func TestRenderDetailsKubernetesStyle(t *testing.T) {
	deployment := fixtureDeployment()
	var out bytes.Buffer
	RenderDetails(&out, deployment)
	got := out.String()

	for _, want := range []string{
		"Name:          workspace-service",
		"ID:            dpl-a1b2c3d4",
		"Tool:          sdt-a1b2c3d4",
		"Status:        ACTIVE",
		"Tags:          env=test, owner=runtime",
		"Created:       2026-08-22T08:00:00Z",
		"Updated:       2026-08-24T08:00:00Z",
		"Scaling:\n  Min Instances:                0\n  Max Instances:                10\n  Max Requests per Instance:    100",
		"Lifecycle:\n  Idle Action:                  PAUSE\n  Idle Timeout:                 5m",
		"Affinity:\n  Mode:                         EXCLUSIVE\n  Header:                       X-Session-ID",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("details missing %q:\n%s", want, got)
		}
	}
}

func TestRenderListUsesFrozenColumnsAndKubernetesAge(t *testing.T) {
	now := time.Date(2026, 8, 25, 8, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	RenderList(&out, []apivalue.Object{fixtureDeployment()}, 1, now)
	got := out.String()
	if !strings.Contains(got, "ID            NAME               TOOL          STATUS  SCALING   LIFECYCLE  AFFINITY   AGE") {
		t.Fatalf("unexpected table header:\n%s", got)
	}
	if !strings.Contains(got, "dpl-a1b2c3d4  workspace-service  sdt-a1b2c3d4  ACTIVE  0/10×100  PAUSE/5m   EXCLUSIVE  3d") {
		t.Fatalf("unexpected table row:\n%s", got)
	}
}

func TestAgeMatchesKubernetesHumanDurationThresholds(t *testing.T) {
	now := time.Date(2026, 8, 25, 8, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		created string
		want    string
	}{
		{"2026-08-25T07:59:15Z", "45s"},
		{"2026-08-25T07:54:30Z", "5m30s"},
		{"2026-08-25T04:30:00Z", "3h30m"},
		{"2026-08-22T08:00:00Z", "3d"},
		{"", "-"},
		{"invalid", "-"},
	} {
		if got := Age(tc.created, now); got != tc.want {
			t.Errorf("Age(%q) = %q, want %q", tc.created, got, tc.want)
		}
	}
}

func fixtureDeployment() apivalue.Object {
	return apivalue.Object{
		"DeploymentId":   "dpl-a1b2c3d4",
		"DeploymentName": "workspace-service",
		"ToolId":         "sdt-a1b2c3d4",
		"Status":         "ACTIVE",
		"CreatedTime":    "2026-08-22T08:00:00Z",
		"UpdatedTime":    "2026-08-24T08:00:00Z",
		"ScalingConfiguration": apivalue.Object{
			"MinInstanceCount":              0,
			"MaxInstanceCount":              10,
			"MaxInstanceRequestConcurrency": 100,
		},
		"LifecycleConfiguration": apivalue.Object{
			"IdleAction":         "PAUSE",
			"IdleTimeoutSeconds": 300,
		},
		"AffinityConfiguration": apivalue.Object{
			"Mode":       "EXCLUSIVE",
			"HeaderName": "X-Session-ID",
		},
		"Tags": []apivalue.Object{
			{"Key": "owner", "Value": "runtime"},
			{"Key": "env", "Value": "test"},
		},
	}
}
