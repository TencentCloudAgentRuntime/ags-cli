package instance

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

// browserVNCDeps contains the token acquisition hook needed to construct browser
// access URLs.
type browserVNCDeps struct {
	AcquireToken func(ctx context.Context, instanceID string) (string, error)
}

func browserVNCDef() command.Def { return browserVNCWithRuntime(browserVNCDeps{}) }

func browserVNCWithRuntime(injected browserVNCDeps) command.Def {
	spec := command.Spec{
		ID:    "instance.browser.vnc",
		Path:  []string{"instance", "browser", "vnc"},
		Use:   "vnc <instance-id>",
		Short: "Show VNC URL for browser instance",
		Long: `Show the VNC URL for accessing a browser sandbox instance.

Examples:
  agr instance browser vnc ins-xxxx
  agr instance browser vnc ins-xxxx --port 9000`,
		Args: []command.ArgSpec{
			{Name: "instance-id", Required: true},
		},
		Flags: []command.FlagSpec{
			{Name: "port", Shorthand: "p", Usage: "VNC service port", Type: command.FlagInt, Default: 9000},
		},
		SupportsJSON: true,
		Output:       command.OutputSpec{DataType: "BrowserUrls"},
		Failures:     []string{"INVALID_PORT"},
	}
	return command.Def{
		Spec:   spec,
		Groups: browserGroups(),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			rt := defaultBrowserVNCDeps(injected, deps)
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					return runVNC(ctx, req, deps, rt)
				}),
			}, nil
		},
	}
}

func defaultBrowserVNCDeps(rt browserVNCDeps, deps command.Deps) browserVNCDeps {
	if rt.AcquireToken == nil {
		rt.AcquireToken = deps.AcquireInstanceToken
	}
	return rt
}

func runVNC(ctx context.Context, req command.Request, deps command.Deps, rt browserVNCDeps) (*command.Result, error) {
	instanceID := req.ArgValues["instance-id"]
	if instanceID == "" && len(req.Args) > 0 {
		instanceID = req.Args[0]
	}
	port := req.Flags["port"].Int
	if port == 0 {
		port = 9000
	}
	if port <= 0 || port > 65535 {
		return nil, output.NewError(failure.InvalidPort, fmt.Sprintf("invalid port: %d", port), "Provide a port between 1 and 65535.")
	}
	cfg := config.Resolve(deps.Config)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	accessToken, err := rt.AcquireToken(ctx, instanceID)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire access token: %w", err)
	}

	vncURL := buildVNCURL(instanceID, cfg.Region, cfg.DataPlaneDomain(), accessToken, port)
	cdpURL := buildCDPURL(instanceID, cfg.Region, cfg.DataPlaneDomain(), accessToken, port)
	data := map[string]any{
		"InstanceId": instanceID,
		"VncUrl":     vncURL,
		"CdpUrl":     cdpURL,
	}
	return &command.Result{Data: data, Text: func(w io.Writer) {
		textview.PrintKV(w, []textview.KeyValue{
			{Key: "Instance ID", Value: instanceID},
			{Key: "VNC URL", Value: vncURL},
			{Key: "CDP URL", Value: cdpURL},
		})
	}}, nil
}

func buildVNCURL(instanceID, region, domain, accessToken string, port int) string {
	host := fmt.Sprintf("%d-%s.%s.%s", port, instanceID, region, domain)
	return fmt.Sprintf("https://%s/novnc/vnc_lite.html?&path=websockify?access_token=%s", host, accessToken)
}

func buildCDPURL(instanceID, region, domain, accessToken string, port int) string {
	host := fmt.Sprintf("%d-%s.%s.%s", port, instanceID, region, domain)
	return fmt.Sprintf("https://%s/cdp?access_token=%s", host, accessToken)
}
