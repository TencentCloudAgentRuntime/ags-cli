package deployment

import (
	"context"
	"fmt"
	"log"
	"net"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/deploymenttoken"
	dataplaneproxy "github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/proxy"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// proxyDeps contains process and network seams used by focused tests.
type proxyDeps struct {
	NewProxy func(dataplaneproxy.Options) (dataplaneproxy.Server, error)
	Wait     func(context.Context)
	Now      func() time.Time
}

// proxyDef returns the Deployment local-debugging proxy command.
func proxyDef() command.Def { return proxyWithRuntime(proxyDeps{}) }

func proxyWithRuntime(injected proxyDeps) command.Def {
	spec := command.Spec{
		ID:    "deployment.proxy",
		Path:  []string{"deployment", "proxy"},
		Use:   "proxy <deployment-id> [local-port:]<remote-port>",
		Short: "Forward a Deployment HTTP port to a local address",
		Long: `Forward HTTP, SSE, and WebSocket traffic from a local address to a remotely managed Deployment.

This L7 proxy is recommended only for local debugging. It does not proxy raw TCP traffic.

When Deployment affinity is enabled, the proxy captures the affinity ID returned by the service, prints it, and reuses it for later HTTP, SSE, and WebSocket requests. Use --affinity-id to resume a known affinity session.

Port syntax:
  <remote-port>                 Use the same local and remote port
  <local-port>:<remote-port>    Use a different local port`,
		Examples: []string{
			"Example - Forward the same local and remote port:\n  agr deployment proxy dpl-a1b2c3d4 8080",
			"Example - Avoid a local port conflict:\n  agr deployment proxy dpl-a1b2c3d4 3000:8080",
			"Example - Log proxied request paths without queries or access tokens:\n  agr deployment proxy dpl-a1b2c3d4 3000:8080 --verbose",
			"Example - Resume a known affinity session:\n  agr deployment proxy dpl-a1b2c3d4 3000:8080 --affinity-id session-a1b2c3d4",
		},
		Args: []command.ArgSpec{
			{Name: "deployment-id", Required: true, Description: "Deployment ID."},
			{Name: "port", Required: true, Description: "[local-port:]remote-port mapping."},
		},
		Flags: []command.FlagSpec{
			{Name: "address", Usage: "Local address to bind to", Type: command.FlagString, Default: "127.0.0.1"},
			{Name: "affinity-id", Usage: "Initial affinity ID for a Deployment with affinity enabled", Type: command.FlagString},
			{Name: "verbose", Usage: "Log request paths as-is; queries and access tokens are omitted", Type: command.FlagBool},
		},
		Failures: []string{"AFFINITY_DISABLED", "INVALID_ADDRESS", "INVALID_PORT"},
	}
	return command.Def{
		Spec:   spec,
		Groups: apicli.GroupsFor("deployment"),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			cp := deps.Deployments
			if cp == nil {
				return command.Runtime{}, fmt.Errorf("deployment.proxy requires Deployment control-plane support")
			}
			runtime := defaultProxyDeps(injected)
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				return runProxy(ctx, req, deps, cp, runtime)
			})}, nil
		},
	}
}

func defaultProxyDeps(runtime proxyDeps) proxyDeps {
	if runtime.NewProxy == nil {
		runtime.NewProxy = func(options dataplaneproxy.Options) (dataplaneproxy.Server, error) {
			return dataplaneproxy.New(options)
		}
	}
	if runtime.Wait == nil {
		runtime.Wait = waitForSignal
	}
	if runtime.Now == nil {
		runtime.Now = time.Now
	}
	return runtime
}

func runProxy(ctx context.Context, req command.Request, deps command.Deps, cp command.DeploymentPlane, runtime proxyDeps) (*command.Result, error) {
	deploymentID := positional(req, "deployment-id", 0)
	portSpec := positional(req, "port", 1)
	localPort, remotePort, err := parsePortSpec(portSpec)
	if err != nil {
		return nil, output.NewError(failure.InvalidPort, fmt.Sprintf("invalid port specification: %v", err), "Use [local-port:]remote-port with values between 1 and 65535.")
	}
	address := req.Flags["address"].String
	if address == "" {
		address = "127.0.0.1"
	}
	if err := dataplaneproxy.ValidateListenAddress(address); err != nil {
		return nil, err
	}
	cfg := config.Resolve(deps.Config)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if !isLoopbackAddress(address) {
		fmt.Fprintf(deps.IO.ErrOut, "Warning: binding to %s exposes the local debugging proxy to the network.\n", address)
	}
	deployment, err := cp.GetDeployment(ctx, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("failed to get deployment: %w", err)
	}
	affinityID := req.Flags["affinity-id"].String
	affinityHeader, affinityEnabled := deploymentAffinity(deployment)
	if affinityID != "" && !affinityEnabled {
		return nil, output.NewError(failure.AffinityDisabled,
			fmt.Sprintf("deployment %s does not enable affinity", deploymentID),
			"Remove --affinity-id or enable affinity when creating the Deployment.",
		)
	}

	tokenLifecycle, cancelTokens := context.WithCancel(ctx)
	defer cancelTokens()
	token := deploymenttoken.NewTokenSource(tokenLifecycle, cp, deploymentID, runtime.Now)
	domain := fmt.Sprintf("%s.agents.%s", cfg.Region, cfg.DataPlaneDomain())
	listenAddress := net.JoinHostPort(address, strconv.Itoa(localPort))
	var affinityOptions *dataplaneproxy.AffinityOptions
	if affinityEnabled {
		affinityOptions = &dataplaneproxy.AffinityOptions{
			HeaderName: affinityHeader,
			InitialID:  affinityID,
			OnIDChange: func(id string) {
				fmt.Fprintf(deps.IO.Out, "Affinity ID: %s\n", id)
			},
		}
	}
	proxy, err := runtime.NewProxy(dataplaneproxy.Options{
		Logger:          log.New(deps.Diagnostics(), "", log.LstdFlags),
		InstanceID:      deploymentID,
		Domain:          domain,
		RemotePort:      remotePort,
		TokenProvider:   token,
		RewriteOrigin:   true,
		PreserveHeaders: true,
		Affinity:        affinityOptions,
		ListenAddress:   listenAddress,
		Verbose:         req.Flags["verbose"].Bool,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create deployment proxy: %w", err)
	}
	actualAddress, err := proxy.Start()
	if err != nil {
		return nil, fmt.Errorf("failed to start deployment proxy: %w", err)
	}

	fmt.Fprintln(deps.IO.Out, "Deployment proxy is recommended only for local debugging.")
	fmt.Fprintf(deps.IO.Out, "Forwarding from %s -> %d\n", actualAddress, remotePort)
	fmt.Fprintf(deps.IO.Out, "  Local:  http://%s\n", actualAddress)
	fmt.Fprintf(deps.IO.Out, "  Remote: https://%d-%s.%s\n", remotePort, deploymentID, domain)
	if affinityID != "" {
		fmt.Fprintf(deps.IO.Out, "Affinity ID: %s\n", affinityID)
	}
	fmt.Fprintln(deps.IO.Out, "\nPress Ctrl+C to stop.")

	runtime.Wait(ctx)
	cancelTokens()
	fmt.Fprintln(deps.IO.Out, "\nStopping proxy...")
	proxy.Stop()
	return &command.Result{StreamDone: true}, nil
}

const defaultAffinityHeader = "X-Tencent-Agr-Affinity-Id"

func deploymentAffinity(deployment apivalue.Object) (string, bool) {
	affinity := deployment.Object("AffinityConfiguration")
	if strings.TrimSpace(affinity.String("Mode")) == "" {
		return "", false
	}
	header := affinity.String("HeaderName")
	if header == "" {
		header = defaultAffinityHeader
	}
	return header, true
}

func parsePortSpec(spec string) (int, int, error) {
	parts := strings.Split(spec, ":")
	if len(parts) == 1 {
		port, err := validPort(parts[0], "port")
		return port, port, err
	}
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("expected [local-port:]remote-port")
	}
	local, err := validPort(parts[0], "local port")
	if err != nil {
		return 0, 0, err
	}
	remote, err := validPort(parts[1], "remote port")
	if err != nil {
		return 0, 0, err
	}
	return local, remote, nil
}

func validPort(value, label string) (int, error) {
	port, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q", label, value)
	}
	if port < 1 || port > 65535 {
		return 0, fmt.Errorf("%s must be between 1 and 65535, got %d", label, port)
	}
	return port, nil
}

func waitForSignal(ctx context.Context) {
	waitCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-waitCtx.Done()
}

func positional(req command.Request, name string, index int) string {
	if value := req.ArgValues[name]; value != "" {
		return value
	}
	if index < len(req.Args) {
		return req.Args[index]
	}
	return ""
}

func isLoopbackAddress(address string) bool {
	return address == "127.0.0.1" || address == "localhost" || address == "::1"
}
