package instance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/adbtunnel"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/tunnelstore"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

// Tunnel is the foreground or daemon ADB tunnel process managed by this command.
type Tunnel interface {
	Start() (string, error)
	Probe() error
	Stop()
}

// MobileTunnelDeps contains token, config, tunnel construction, and signal-wait hooks
// that tests can replace without opening a real tunnel.
type MobileTunnelDeps struct {
	AcquireToken   func(ctx context.Context, instanceID string) (string, error)
	ValidateConfig func() error
	NewTunnel      func(adbtunnel.TunnelOptions) (Tunnel, error)
	Wait           func(context.Context)
	StopTimeout    time.Duration
}

func mobileTunnelDef() command.Def { return MobileTunnelWithRuntime(MobileTunnelDeps{}) }

// MobileTunnelWithRuntime overrides process-specific services for this command.
func MobileTunnelWithRuntime(injected MobileTunnelDeps) command.Def {
	spec := command.Spec{
		ID:       "instance.mobile.tunnel",
		Path:     []string{"instance", "mobile", "tunnel"},
		Use:      "tunnel <instance-id>",
		Short:    "Run ADB tunnel in foreground (used internally by connect)",
		Hidden:   true,
		Args:     []command.ArgSpec{{Name: "instance-id", Required: true}},
		Flags:    []command.FlagSpec{{Name: "daemon", Usage: "Run in daemon mode (used by connect)", Type: command.FlagBool}, {Name: "port", Usage: "Local port to listen on (0 = auto-assign)", Type: command.FlagInt, Default: 0}},
		Output:   command.OutputSpec{DataType: "MobileTunnel"},
		Failures: []string{"INVALID_PORT", "NETWORK_ERROR", "PORT_IN_USE", "TUNNEL_AUTH_FAILED", "TUNNEL_ERROR"},
	}
	return command.Def{
		Spec:   spec,
		Groups: mobileGroups(),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			rt := defaultMobileTunnelDeps(injected, deps)
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				return runTunnel(ctx, req, deps, rt)
			})}, nil
		},
	}
}

func defaultMobileTunnelDeps(rt MobileTunnelDeps, deps command.Deps) MobileTunnelDeps {
	if rt.AcquireToken == nil {
		rt.AcquireToken = deps.AcquireInstanceToken
	}
	if rt.ValidateConfig == nil {
		rt.ValidateConfig = config.Resolve(deps.Config).Validate
	}
	if rt.NewTunnel == nil {
		rt.NewTunnel = func(opts adbtunnel.TunnelOptions) (Tunnel, error) {
			return adbtunnel.New(opts)
		}
	}
	if rt.Wait == nil {
		rt.Wait = waitForSignal
	}
	if rt.StopTimeout == 0 {
		rt.StopTimeout = 5 * time.Second
	}
	return rt
}

func runTunnel(ctx context.Context, req command.Request, deps command.Deps, rt MobileTunnelDeps) (result *command.Result, retErr error) {
	instanceID := req.ArgValues["instance-id"]
	if instanceID == "" && len(req.Args) > 0 {
		instanceID = req.Args[0]
	}
	daemon := req.Flags["daemon"].Bool
	readyWritten := false
	defer func() {
		if daemon && !readyWritten && retErr != nil {
			classified := deps.Classify(retErr)
			_ = json.NewEncoder(deps.IO.Out).Encode(adbtunnel.ReadyMessage{
				Status: "error", Failure: classified.Failure, ExitCode: classified.ExitCode,
				SDKCode: classified.Failure.SDKCode(),
			})
		}
	}()
	logger := log.New(deps.Diagnostics(), "", log.LstdFlags)
	port := req.Flags["port"].Int
	if port < 0 || port > 65535 {
		return nil, output.NewError(failure.InvalidPort, "--port must be between 0 and 65535", "Use 0 for an automatically assigned port, or a port from 1 to 65535.")
	}
	if err := rt.ValidateConfig(); err != nil {
		return nil, err
	}

	cfg := config.Resolve(deps.Config)
	listenAddr := "127.0.0.1:0"
	if port > 0 {
		listenAddr = fmt.Sprintf("127.0.0.1:%d", port)
	}
	tunnel, err := rt.NewTunnel(adbtunnel.TunnelOptions{
		InstanceID: instanceID,
		Domain:     cfg.DataPlaneRegionDomain(),
		TokenProvider: func() (string, error) {
			token, err := rt.AcquireToken(ctx, instanceID)
			if err == nil {
				// Register every token the tunnel sends, whichever provider issued it.
				redact.Register(ctx, token)
			}
			return token, err
		},
		ListenAddress: listenAddr,
		Insecure:      false,
		OnStateChange: makeStateChangeHandler(instanceID, logger),
		Logger:        logger,
	})
	if err != nil {
		return nil, classifyTunnelError(fmt.Errorf("failed to create tunnel: %w", err), cfg)
	}

	addr, err := tunnel.Start()
	if err != nil {
		if isAddressInUse(err) {
			return nil, output.NewError(failure.PortInUse, fmt.Sprintf("local port %d is already in use", port), "Choose another --port or use --port 0.").WithCause(err)
		}
		return nil, classifyTunnelError(fmt.Errorf("failed to start tunnel: %w", err), cfg)
	}

	if err := tunnel.Probe(); err != nil {
		tunnel.Stop()
		return nil, classifyProbeError(fmt.Errorf("upstream probe failed: %w", err), cfg)
	}

	_, portStr, _ := strings.Cut(addr, ":")
	if daemon {
		msg := adbtunnel.ReadyMessage{Status: "ready", Port: mustAtoi(portStr), PID: os.Getpid()}
		if err := json.NewEncoder(deps.IO.Out).Encode(msg); err != nil {
			tunnel.Stop()
			return nil, classifyTunnelError(fmt.Errorf("failed to write ready message: %w", err), cfg)
		}
		readyWritten = true
	} else {
		fmt.Fprintf(deps.IO.Out, "[Ready] ADB Tunnel established at %s\n", addr)
		fmt.Fprintln(deps.IO.Out, "[Ready] Press Ctrl+C to disconnect.")
	}

	rt.Wait(ctx)

	if !daemon {
		fmt.Fprintln(deps.IO.Out, "\n[INFO] Shutting down ADB tunnel...")
	}

	shutdownDone := make(chan struct{})
	go func() {
		tunnel.Stop()
		close(shutdownDone)
	}()

	select {
	case <-shutdownDone:
	case <-time.After(rt.StopTimeout):
		if !daemon {
			fmt.Fprintln(deps.IO.Out, "[WARN] Graceful shutdown timed out. Forcing exit.")
		}
	}

	return &command.Result{StreamDone: true}, nil
}

func waitForSignal(ctx context.Context) {
	waitCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-waitCtx.Done()
}

func mustAtoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func classifyTunnelError(err error, cfg *config.Config) error {
	classified := client.ClassifyErrorWithConfig(err, cfg)
	if classified.Failure.Code == "INTERNAL_ERROR" {
		return output.NewCLIError(&output.Failure{Code: string(failure.TunnelError), Kind: output.KindGenericError, Message: err.Error(), Hint: "Inspect the reported tunnel operation; use --debug for the underlying cause."}).WithCause(err)
	}
	return classified
}

func classifyProbeError(err error, cfg *config.Config) error {
	var handshake *adbtunnel.HandshakeError
	if !errors.As(err, &handshake) {
		return classifyTunnelError(err, cfg)
	}
	classified := client.ClassifyErrorWithConfig(err, cfg)
	if classified.Failure.Code == "INTERNAL_ERROR" && (handshake.HTTPStatus == http.StatusUnauthorized || handshake.HTTPStatus == http.StatusForbidden) {
		classified = output.NewCLIError(&output.Failure{Code: string(failure.TunnelAuthFailed), Kind: output.KindAuthOrPermission, Message: err.Error(), Hint: "Check the tunnel access token and permissions, then reconnect."}).WithCause(err)
	}
	if classified.Failure.Code == "INTERNAL_ERROR" {
		classified = output.NewCLIError(&output.Failure{
			Code: string(failure.NetworkError), Kind: output.KindNetwork, Message: err.Error(),
			Hint: "Check the tunnel endpoint, network, and access token. Inspect Failure.Details.HTTPStatus when present.",
		}).WithCause(err)
	}
	failure := *classified.Failure
	failure.Details = maps.Clone(classified.Failure.Details)
	if failure.Details == nil {
		failure.Details = map[string]any{}
	}
	failure.Details["Stage"] = "websocket_handshake"
	if handshake.Endpoint != "" {
		failure.Details["Endpoint"] = handshake.Endpoint
	}
	if handshake.TimeoutMs > 0 {
		failure.Details["TimeoutMs"] = handshake.TimeoutMs
	}
	if handshake.RequestID != "" {
		failure.Details["RequestId"] = handshake.RequestID
	}
	if handshake.HTTPStatus != 0 {
		failure.Details["HTTPStatus"] = handshake.HTTPStatus
	}
	copy := *classified
	copy.Failure = &failure
	return &copy
}

// makeStateChangeHandler returns an OnStateChange callback that updates the
// tunnel's status in the persistent tunnel store. This allows `mobile list`
// to display the real health state without probing each tunnel.
func makeStateChangeHandler(instanceID string, logger *log.Logger) func(adbtunnel.TunnelState) {
	return func(state adbtunnel.TunnelState) {
		store, err := tunnelstore.NewStore()
		if err != nil {
			logger.Printf("[WARN] Failed to open tunnel store for status update: %v", err)
			return
		}
		var status string
		var degradedAt *time.Time
		switch state {
		case adbtunnel.StateDegraded:
			status = "unreachable"
			now := time.Now()
			degradedAt = &now
		default:
			status = "connected"
		}
		if err := store.UpdateStatus(instanceID, status, degradedAt); err != nil {
			logger.Printf("[WARN] Failed to update tunnel status in store: %v", err)
		}
	}
}
