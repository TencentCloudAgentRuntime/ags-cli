// Package deploymentview renders Deployment responses consistently across
// deployment resource commands.
package deploymentview

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/tooltags"
)

// RenderDetails writes a Kubernetes describe-style Deployment view.
func RenderDetails(w io.Writer, deployment apivalue.Object) {
	if deployment == nil {
		fmt.Fprintln(w, "Deployment: <none>")
		return
	}
	tags := strings.Join(tooltags.Sorted(deployment.Objects("Tags")), ", ")
	if tags == "" {
		tags = "<none>"
	}
	writeField := func(key, value string) {
		if value == "" {
			value = "<none>"
		}
		fmt.Fprintf(w, "%-15s%s\n", key+":", value)
	}
	writeField("Name", deployment.String("DeploymentName"))
	writeField("ID", deployment.String("DeploymentId"))
	writeField("Tool", deployment.String("ToolId"))
	writeField("Status", deployment.String("Status"))
	if reason := deployment.String("StatusReason"); reason != "" {
		writeField("Status Reason", reason)
	}
	writeField("Tags", tags)
	writeField("Created", deployment.String("CreatedTime"))
	writeField("Updated", deployment.String("UpdatedTime"))

	scaling := deployment.Object("ScalingConfiguration")
	fmt.Fprintln(w, "Scaling:")
	writeSectionField(w, "Min Instances", valueOrDash(scaling.Display("MinInstanceCount")))
	writeSectionField(w, "Max Instances", valueOrDash(scaling.Display("MaxInstanceCount")))
	writeSectionField(w, "Max Requests per Instance", valueOrDash(scaling.Display("MaxInstanceRequestConcurrency")))

	lifecycle := deployment.Object("LifecycleConfiguration")
	fmt.Fprintln(w, "Lifecycle:")
	writeSectionField(w, "Idle Action", lifecycle.String("IdleAction"))
	writeSectionField(w, "Idle Timeout", idleTimeout(lifecycle))

	affinity := deployment.Object("AffinityConfiguration")
	fmt.Fprintln(w, "Affinity:")
	writeSectionField(w, "Mode", affinity.String("Mode"))
	writeSectionField(w, "Header", affinity.String("HeaderName"))
}

// RenderList writes the frozen Deployment list columns and pagination hint.
func RenderList(w io.Writer, deployments []apivalue.Object, total int, now time.Time) {
	if len(deployments) == 0 {
		fmt.Fprintln(w, "No deployments found")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tTOOL\tSTATUS\tSCALING\tLIFECYCLE\tAFFINITY\tAGE")
	for _, deployment := range deployments {
		if deployment == nil {
			continue
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			valueOrDash(deployment.String("DeploymentId")),
			valueOrDash(deployment.String("DeploymentName")),
			valueOrDash(deployment.String("ToolId")),
			valueOrDash(deployment.String("Status")),
			ScalingSummary(deployment.Object("ScalingConfiguration")),
			LifecycleSummary(deployment.Object("LifecycleConfiguration")),
			AffinitySummary(deployment.Object("AffinityConfiguration")),
			Age(deployment.String("CreatedTime"), now),
		)
	}
	_ = tw.Flush()
	if total > len(deployments) {
		fmt.Fprintf(w, "\nShowing %d of %d items (use --offset and --limit for pagination)\n", len(deployments), total)
	}
}

// ScalingSummary returns the compact min/max×per-instance concurrency form.
func ScalingSummary(configuration apivalue.Object) string {
	if configuration == nil {
		return "-"
	}
	return fmt.Sprintf("%s/%s×%s",
		valueOrDash(configuration.Display("MinInstanceCount")),
		valueOrDash(configuration.Display("MaxInstanceCount")),
		valueOrDash(configuration.Display("MaxInstanceRequestConcurrency")),
	)
}

// LifecycleSummary returns the compact ACTION/timeout form.
func LifecycleSummary(configuration apivalue.Object) string {
	if configuration == nil {
		return "-"
	}
	return fmt.Sprintf("%s/%s", valueOrDash(configuration.String("IdleAction")), idleTimeout(configuration))
}

// AffinitySummary returns the configured affinity mode.
func AffinitySummary(configuration apivalue.Object) string {
	if configuration == nil {
		return "-"
	}
	return valueOrDash(configuration.String("Mode"))
}

// Age returns elapsed time since creation using Kubernetes HumanDuration
// thresholds. Invalid or absent timestamps render as a dash.
func Age(created string, now time.Time) string {
	if created == "" {
		return "-"
	}
	parsed, err := time.Parse(time.RFC3339, created)
	if err != nil {
		return "-"
	}
	return humanDuration(now.Sub(parsed))
}

func humanDuration(duration time.Duration) string {
	if seconds := int(duration.Seconds()); seconds < -1 {
		return "<invalid>"
	} else if seconds < 0 {
		return "0s"
	} else if seconds < 120 {
		return fmt.Sprintf("%ds", seconds)
	}
	minutes := int(duration / time.Minute)
	if minutes < 10 {
		seconds := int(duration/time.Second) % 60
		if seconds == 0 {
			return fmt.Sprintf("%dm", minutes)
		}
		return fmt.Sprintf("%dm%ds", minutes, seconds)
	}
	if minutes < 180 {
		return fmt.Sprintf("%dm", minutes)
	}
	hours := int(duration / time.Hour)
	if hours < 8 {
		minutes = int(duration/time.Minute) % 60
		if minutes == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh%dm", hours, minutes)
	}
	if hours < 48 {
		return fmt.Sprintf("%dh", hours)
	}
	if hours < 24*8 {
		if remainder := hours % 24; remainder != 0 {
			return fmt.Sprintf("%dd%dh", hours/24, remainder)
		}
		return fmt.Sprintf("%dd", hours/24)
	}
	if hours < 24*365*2 {
		return fmt.Sprintf("%dd", hours/24)
	}
	if hours < 24*365*8 {
		days := (hours / 24) % 365
		if days != 0 {
			return fmt.Sprintf("%dy%dd", hours/24/365, days)
		}
	}
	return fmt.Sprintf("%dy", hours/24/365)
}

func writeSectionField(w io.Writer, key, value string) {
	if value == "" {
		value = "<none>"
	}
	fmt.Fprintf(w, "  %-30s%s\n", key+":", value)
}

func idleTimeout(configuration apivalue.Object) string {
	if configuration["IdleTimeoutSeconds"] == nil {
		return "-"
	}
	return compactDuration(time.Duration(configuration.Int64("IdleTimeoutSeconds")) * time.Second)
}

func compactDuration(duration time.Duration) string {
	if duration >= time.Hour && duration%time.Hour == 0 {
		return fmt.Sprintf("%dh", int64(duration/time.Hour))
	}
	if duration >= time.Minute && duration%time.Minute == 0 {
		return fmt.Sprintf("%dm", int64(duration/time.Minute))
	}
	return fmt.Sprintf("%ds", int64(duration/time.Second))
}

func valueOrDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}
