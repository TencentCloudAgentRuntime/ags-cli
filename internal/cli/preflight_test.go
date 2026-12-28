package cli

import (
	"errors"
	"slices"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func TestConfigPreflightCommandSet(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		withFreshCLI(t, func() {
			rootCmd.InitDefaultHelpCmd()
			var skipped []string
			seen := make(map[string]bool)
			var walk func(*cobra.Command)
			walk = func(cmd *cobra.Command) {
				id := canonicalCommandID(cmd)
				seen[id] = shouldSkipConfigPreflight(cmd)
				if seen[id] {
					skipped = append(skipped, id)
				}
				for _, child := range cmd.Commands() {
					walk(child)
				}
			}
			walk(rootCmd)
			slices.Sort(skipped)
			want := []string{"completion", "config", "config.path", "config.set", "config.show", "doctor", "explain", "help", "init", "schema", "status", "version"}
			if !slices.Equal(skipped, want) {
				t.Errorf("skipping config preflight for %v, want %v", skipped, want)
			}
			check := []string{"registry.record.version", "registry.record.version.list", "mcp.serve", "update"}
			if apimeta.ActiveChannel() == apimeta.Preview {
				check = append(check, "harness.status")
			}
			for _, id := range check {
				if skip, ok := seen[id]; !ok || skip {
					t.Errorf("%s: found=%t skip=%t, want a command that validates config", id, ok, skip)
				}
			}
		})
	})
}

func TestConfigPreflightHonorsHiddenDefinition(t *testing.T) {
	const id = "hidden-probe"
	t.Cleanup(RegisterRegistrySchemaDefsForTest([]command.Def{{
		Spec: command.Spec{ID: id, Path: []string{id}, Hidden: true, SkipConfigPreflight: true},
	}}))
	root, probe := &cobra.Command{Use: "agr"}, &cobra.Command{Use: id, Hidden: true}
	root.AddCommand(probe)
	if !shouldSkipConfigPreflight(probe) {
		t.Fatal("hidden command lost its explicit preflight setting")
	}
}

func TestCobraUsageClassification(t *testing.T) {
	check := func(err error, code string, exit int) {
		t.Helper()
		if err == nil {
			t.Fatal("expected a validation error")
		}
		got := ClassifyCLIError(err)
		if got.Failure.Code != code || got.ExitCode != exit {
			t.Errorf("%v: got %s exit %d, want %s exit %d", err, got.Failure.Code, got.ExitCode, code, exit)
		}
	}
	for _, arg := range []string{"---bad", "--count=nan", "--unknown", "--count"} {
		flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
		flags.Int("count", 0, "")
		check(flags.Parse([]string{arg}), "INVALID_USAGE", output.ExitUsage)
	}

	root := &cobra.Command{Use: "agr"}
	cmd := &cobra.Command{Use: "demo", ValidArgs: []string{"good"}}
	root.AddCommand(cmd)
	cmd.Flags().Bool("first", false, "")
	cmd.Flags().Bool("second", false, "")
	if err := cmd.MarkFlagRequired("first"); err != nil {
		t.Fatal(err)
	}
	cmd.MarkFlagsOneRequired("first", "second")
	cmd.MarkFlagsRequiredTogether("first", "second")
	for _, err := range []error{
		cobra.NoArgs(cmd, []string{"bad"}),
		cobra.OnlyValidArgs(cmd, []string{"bad"}),
		cobra.MinimumNArgs(1)(cmd, nil),
		cobra.ExactArgs(1)(cmd, nil),
		cobra.MaximumNArgs(0)(cmd, []string{"bad"}),
		cmd.ValidateRequiredFlags(), cmd.ValidateFlagGroups(),
		&cobraFlagUsageError{errors.New("custom parser failure")},
	} {
		check(err, "INVALID_USAGE", output.ExitUsage)
	}
	if err := cmd.Flags().Set("first", "true"); err != nil {
		t.Fatal(err)
	}
	check(cmd.ValidateFlagGroups(), "INVALID_USAGE", output.ExitUsage)
	for _, msg := range []string{
		`unknown command "x" for "agr"`, "unknown command: foo",
		"accepts 1 arg(s), received 2", "accepts at most 1 arg(s), got 2",
		"requires at least 1 arg(s), only received 0",
	} {
		check(errors.New(msg), "INVALID_USAGE", output.ExitUsage)
	}
	for _, msg := range []string{
		"instance.delete requires command.Deps.InstanceDeletion",
		"authentication required", "service accepts JSON only", "invalid argument",
		"backend returned unknown command", "unknown flag in internal metadata",
		"unknown command metadata failed", "internal codec accepts optional arg(s)",
		"required flag(s) metadata missing",
		"backend at least one of the flags in the group metadata is missing",
	} {
		check(errors.New(msg), "INTERNAL_ERROR", output.ExitGenericError)
	}
}
