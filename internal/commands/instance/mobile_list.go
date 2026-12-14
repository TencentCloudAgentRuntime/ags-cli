package instance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/tunnelstore"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

func mobileListDef() command.Def { return mobileListWithRuntime(mobileStoreDeps{}) }

func mobileListWithRuntime(injected mobileStoreDeps) command.Def {
	spec := command.Spec{
		ID:           "instance.mobile.list",
		Path:         []string{"instance", "mobile", "list"},
		Use:          "list",
		Short:        "List active mobile instance connections",
		SupportsJSON: true,
		LocalOnly:    true,
		Flags:        []command.FlagSpec{{Name: "prune", Usage: "Remove unreachable connections (kill tunnel, adb disconnect)", Type: command.FlagBool}},
		Output:       command.OutputSpec{DataType: "MobileConnectionList"},
	}
	return command.Def{
		Spec:   spec,
		Groups: mobileGroups(),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			rt := defaultMobileStoreDeps(injected, deps)
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				prune := false
				if flag, ok := req.Flags["prune"]; ok {
					prune = flag.Bool
				}
				return runList(ctx, deps, rt, prune)
			})}, nil
		},
	}
}

// entryStatus returns the display status for a tunnel entry.
// Empty Status field (from older tunnel daemons) defaults to "connected".
func entryStatus(entry tunnelstore.TunnelEntry) string {
	if entry.Status == "" {
		return "connected"
	}
	return entry.Status
}

func runList(_ context.Context, deps command.Deps, rt mobileStoreDeps, prune bool) (*command.Result, error) {
	store, err := rt.NewStore()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize tunnel store: %w", err)
	}
	list := store.List
	if deps.Globals.ReadOnly {
		list = store.ListReadOnly
	}
	entries, err := list()
	if err != nil {
		var recovered *tunnelstore.CorruptStoreRecoveredError
		if errors.As(err, &recovered) {
			data := map[string]any{"Items": []map[string]any{}, "Total": 0}
			return &command.Result{
				Data:     data,
				Warnings: []string{recovered.Error()},
				Text: func(w io.Writer) {
					fmt.Fprintln(deps.IO.ErrOut, "No active connections")
					fmt.Fprintf(deps.IO.ErrOut, "Warning: %s\n", recovered.Error())
				},
			}, nil
		}
		return nil, fmt.Errorf("failed to list tunnels: %w", err)
	}

	// --prune: clean up unreachable entries
	if prune && !deps.Globals.ReadOnly {
		pruneUnreachable(deps, rt, store, entries)
		// Re-read entries after pruning
		entries, err = store.List()
		if err != nil {
			return nil, fmt.Errorf("failed to re-read tunnel store after prune: %w", err)
		}
	}

	items := make([]map[string]any, 0, len(entries))
	for id, entry := range entries {
		addr := fmt.Sprintf("127.0.0.1:%d", entry.Port)
		status := entryStatus(entry)
		items = append(items, map[string]any{
			"InstanceId": id,
			"AdbAddress": addr,
			"Port":       entry.Port,
			"Pid":        entry.PID,
			"CreatedAt":  entry.CreatedAt.Format(time.RFC3339),
			"Status":     status,
		})
	}
	data := map[string]any{"Items": items, "Total": len(items)}
	return &command.Result{Data: data, Text: func(w io.Writer) {
		if len(entries) == 0 {
			fmt.Fprintln(deps.IO.ErrOut, "No active connections.")
			fmt.Fprintln(deps.IO.ErrOut, "Use 'agr instance mobile connect <instance-id>' to connect.")
			return
		}
		headers := []string{"INSTANCE", "ADB ADDRESS", "STATUS"}
		rows := make([][]string, 0, len(entries))
		for id, entry := range entries {
			addr := fmt.Sprintf("127.0.0.1:%d", entry.Port)
			rows = append(rows, []string{id, addr, entryStatus(entry)})
		}
		textview.PrintTable(w, headers, rows)
	}}, nil
}

// pruneUnreachable removes entries marked as "unreachable" by killing the tunnel
// process, disconnecting ADB, and removing the store entry.
func pruneUnreachable(deps command.Deps, rt mobileStoreDeps, store mobileStore, entries map[string]tunnelstore.TunnelEntry) {
	adbPath, _ := rt.RequireADB()
	for id, entry := range entries {
		if entryStatus(entry) != "unreachable" {
			continue
		}
		// Disconnect ADB first (best-effort)
		if adbPath != "" {
			addr := fmt.Sprintf("127.0.0.1:%d", entry.Port)
			_ = rt.RunADB(adbPath, "disconnect", addr)
		}
		// Kill tunnel process and remove store entry
		if err := store.Cleanup(id); err != nil {
			fmt.Fprintf(deps.IO.ErrOut, "Warning: failed to cleanup %s: %v\n", id, err)
		} else {
			fmt.Fprintf(deps.IO.ErrOut, "Pruned unreachable tunnel: %s\n", id)
		}
	}
}
