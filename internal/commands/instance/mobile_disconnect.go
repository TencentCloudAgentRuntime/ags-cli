package instance

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/mobileadb"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/tunnelstore"
)

// mobileStore is the tunnel registry dependency used to find and clean up mobile
// connections.
type mobileStore interface {
	Get(string) (tunnelstore.TunnelEntry, bool, error)
	List() (map[string]tunnelstore.TunnelEntry, error)
	ListReadOnly() (map[string]tunnelstore.TunnelEntry, error)
	Cleanup(string) error
	CleanupAll() error
}

// mobileStoreDeps contains store and adb hooks that tests can replace without
// touching the local adb daemon or tunnel registry.
type mobileStoreDeps struct {
	NewStore   func() (mobileStore, error)
	RequireADB func() (string, error)
	RunADB     func(adbPath string, args ...string) error
}

func mobileDisconnectDef() command.Def { return mobileDisconnectWithRuntime(mobileStoreDeps{}) }

func mobileDisconnectWithRuntime(injected mobileStoreDeps) command.Def {
	spec := command.Spec{
		ID:    "instance.mobile.disconnect",
		Path:  []string{"instance", "mobile", "disconnect"},
		Use:   "disconnect [instance-id]",
		Short: "Disconnect from mobile instance",
		Args:  []command.ArgSpec{{Name: "instance-id"}},
		Flags: []command.FlagSpec{{Name: "all", Usage: "Disconnect all active connections", Type: command.FlagBool}},
		Output: command.OutputSpec{
			DataType: "MobileDisconnectResult",
		},
		SupportsJSON: true,
		LocalOnly:    true,
		Failures:     []string{"NO_ACTIVE_TUNNEL"},
	}
	return command.Def{
		Spec:   spec,
		Groups: mobileGroups(),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			rt := defaultMobileStoreDeps(injected, deps)
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					return runDisconnect(ctx, req, deps, rt)
				}),
			}, nil
		},
	}
}

func runMobileADB(deps command.Deps, adbPath string, args ...string) error {
	out := deps.IO.Out
	if deps.Globals.IsJSON {
		out = deps.IO.ErrOut
	}
	return mobileadb.Run(adbPath, out, deps.IO.ErrOut, args...)
}

func defaultMobileStoreDeps(rt mobileStoreDeps, deps command.Deps) mobileStoreDeps {
	if rt.NewStore == nil {
		rt.NewStore = func() (mobileStore, error) {
			if deps.Globals.ReadOnly {
				return tunnelstore.NewReadOnlyStore()
			}
			return tunnelstore.NewStore()
		}
	}
	if rt.RequireADB == nil {
		rt.RequireADB = mobileadb.Require
	}
	if rt.RunADB == nil {
		rt.RunADB = func(path string, args ...string) error { return runMobileADB(deps, path, args...) }
	}
	return rt
}

func runDisconnect(_ context.Context, req command.Request, deps command.Deps, rt mobileStoreDeps) (*command.Result, error) {
	all := req.Flags["all"].Bool
	if all && len(req.Args) > 0 {
		return nil, fmt.Errorf("--all cannot be used with an instance-id")
	}
	store, err := rt.NewStore()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize tunnel store: %w", err)
	}
	if all {
		return disconnectAll(store, deps, rt)
	}
	instanceID := req.ArgValues["instance-id"]
	if instanceID == "" && len(req.Args) > 0 {
		instanceID = req.Args[0]
	}
	if instanceID == "" {
		return nil, fmt.Errorf("must specify instance-id or use --all")
	}
	entry, ok, err := store.Get(instanceID)
	if err != nil {
		return nil, fmt.Errorf("failed to read tunnel store: %w", err)
	}
	if !ok {
		return nil, noActiveTunnelError(instanceID, false)
	}
	if adbPath, err := rt.RequireADB(); err == nil {
		adbAddr := fmt.Sprintf("127.0.0.1:%d", entry.Port)
		_ = rt.RunADB(adbPath, "disconnect", adbAddr)
	}
	if err := store.Cleanup(instanceID); err != nil {
		return nil, fmt.Errorf("failed to cleanup tunnel: %w", err)
	}
	data := map[string]any{"InstanceId": instanceID}
	return &command.Result{Data: data, Text: func(w io.Writer) {
		fmt.Fprintf(deps.IO.ErrOut, "disconnected from %s\n", instanceID)
	}}, nil
}

func disconnectAll(store mobileStore, deps command.Deps, rt mobileStoreDeps) (*command.Result, error) {
	entries, err := store.List()
	if err != nil {
		return nil, fmt.Errorf("failed to list tunnels: %w", err)
	}
	if len(entries) == 0 {
		data := map[string]any{"Disconnected": []string{}, "Count": 0}
		return &command.Result{Data: data, Text: func(w io.Writer) {
			fmt.Fprintln(deps.IO.ErrOut, "no active connections")
		}}, nil
	}
	adbPath, _ := rt.RequireADB()
	var disconnected []string
	for id, entry := range entries {
		if adbPath != "" {
			adbAddr := fmt.Sprintf("127.0.0.1:%d", entry.Port)
			_ = rt.RunADB(adbPath, "disconnect", adbAddr)
		}
		disconnected = append(disconnected, id)
	}
	if err := store.CleanupAll(); err != nil {
		return nil, fmt.Errorf("failed to cleanup tunnels: %w", err)
	}
	data := map[string]any{"Disconnected": disconnected, "Count": len(disconnected)}
	return &command.Result{Data: data, Text: func(w io.Writer) {
		for _, id := range disconnected {
			fmt.Fprintf(deps.IO.ErrOut, "disconnected from %s\n", id)
		}
	}}, nil
}
