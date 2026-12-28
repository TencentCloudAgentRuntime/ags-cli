package cli

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestHasEnabledHelpFlag(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{args: nil},
		{args: []string{"status"}},
		{args: []string{"--help"}, want: true},
		{args: []string{"-h"}, want: true},
		{args: []string{"--help=true"}, want: true},
		{args: []string{"-h=1"}, want: true},
		{args: []string{"--help=false"}},
		{args: []string{"-h=false"}},
		{args: []string{"--help=0"}},
		{args: []string{"--help=f"}},
		{args: []string{"--help=bogus"}},
		{args: []string{"--help", "-h=bogus"}},
		{args: []string{"--help=bogus", "--help"}},
		{args: []string{"--", "--help"}},
		{args: []string{"--", "-h"}},
		{args: []string{"--help", "--", "--help=false"}, want: true},
		{args: []string{"--help=true", "--help=false"}},
		{args: []string{"--help=false", "--help=true"}, want: true},
		{args: []string{"--help=true", "-h=false"}},
		{args: []string{"-h=false", "--help"}, want: true},
		{args: []string{"--jq", "--help"}},
		{args: []string{"--jq=--help"}},
		{args: []string{"--jq", "--help", "-h"}, want: true},
	} {
		if got := parseRawArgs(tc.args, true).hasEnabledHelpFlag(); got != tc.want {
			t.Errorf("hasEnabledHelpFlag(%q) = %t, want %t", tc.args, got, tc.want)
		}
	}
	rootCmd.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if flag.NoOptDefVal != "" {
			return
		}
		for _, name := range []string{"--" + flag.Name, "-" + flag.Shorthand} {
			if name != "-" && parseRawArgs([]string{name, "--help"}, true).hasEnabledHelpFlag() {
				t.Errorf("%s consumed --help as a value, but it still enabled help", name)
			}
		}
	})
}

func TestRawHelpAndOutputFlagsRespectArgumentBoundaries(t *testing.T) {
	raw := parseRawArgs([]string{"--jq", "-ojson", "status", "--", "--output", "json"}, true)
	if raw.flagValue("output") != "" {
		t.Fatal("raw output detection accepted a flag value or a forwarded argument")
	}
	raw = parseRawArgs([]string{"status", "-ojson", "--", "--jq", "invalid["}, true)
	if raw.flagValue("output") != "json" || raw.flagValue("jq") != "" {
		t.Fatal("raw flag detection did not respect --")
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--region", "--help", "status", "-o", "ndjson", "-o=json"}, "json"},
		{[]string{"status", "--help", "-o", "json", "-otext"}, "text"},
		{[]string{"status", "--help", "--output=json", "--output=ndjson"}, "ndjson"},
		{[]string{"status", "--help", "-o", "json", "--output="}, ""},
		{[]string{"status", "-o=json", "--", "--output=text"}, "json"},
	} {
		if got := parseRawArgs(tc.args, true).flagValue("output"); got != tc.want {
			t.Errorf("raw output for %q = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestParseRawArgsResolvesNestedMidPathHelp(t *testing.T) {
	group := &cobra.Command{Use: "raw-help"}
	nested := &cobra.Command{Use: "nested"}
	list := &cobra.Command{Use: "list"}
	nested.AddCommand(list)
	group.AddCommand(nested, &cobra.Command{Use: "list"})
	rootCmd.AddCommand(group)
	t.Cleanup(func() { rootCmd.RemoveCommand(group) })

	for _, tc := range []struct {
		args []string
		help bool
	}{
		{[]string{"raw-help", "--help", "nested", "list", "-o", "json"}, true},
		{[]string{"raw-help", "-h", "nested", "list", "-o", "json"}, true},
		{[]string{"raw-help", "-o", "json", "--help", "nested", "list"}, true},
		{[]string{"raw-help", "--help=false", "nested", "list", "-o", "json"}, false},
		{[]string{"raw-help", "nested", "--help", "list", "-o", "json"}, true},
	} {
		raw := parseRawArgs(tc.args, false)
		if raw.target != list || raw.findErr != nil || raw.parseErr != nil || len(raw.positionals) != 0 {
			t.Errorf("parseRawArgs(%q) resolved %s with args=%q, findErr=%v, parseErr=%v, want %s with no positionals",
				tc.args, raw.target.CommandPath(), raw.positionals, raw.findErr, raw.parseErr, list.CommandPath())
		}
		if got := raw.hasEnabledHelpFlag(); got != tc.help {
			t.Errorf("hasEnabledHelpFlag(%q) = %t, want %t", tc.args, got, tc.help)
		}
	}
}

func TestParseRawArgsVersionShorthandCollision(t *testing.T) {
	withFreshCLI(t, func() {
		_, err := ResolveChannel(func(string) string { return "invalid" })
		SetPreviewError(err)
		cmd := &cobra.Command{Use: "raw-version"}
		cmd.Flags().StringP("value", "v", "", "")
		rootCmd.AddCommand(cmd)

		raw := parseRawArgs([]string{"raw-version", "-v", "local"}, false)
		if raw.parseErr != nil || raw.flagValue("value") != "local" || raw.flagValue("version") != "" {
			t.Fatalf("-v did not select the local flag: %+v", raw)
		}
		raw = parseRawArgs([]string{"raw-version", "--version"}, false)
		if raw.parseErr != nil || raw.flagValue("version") != "true" || raw.flagValue("value") != "" {
			t.Fatalf("--version not recognized: %+v", raw)
		}
		if rootCmd.Flags().Lookup("version").Shorthand != "v" || cmd.Flags().Lookup("version") != nil {
			t.Fatal("raw parsing changed the live flags")
		}
	})
}

func TestRawFlagsUseTargetCommandFlags(t *testing.T) {
	group := &cobra.Command{Use: "raw-scan"}
	leaf := &cobra.Command{Use: "leaf", Aliases: []string{"alias"}}
	leaf.Flags().StringP("description", "c", "", "")
	leaf.Flags().BoolP("yes", "y", false, "")
	group.AddCommand(leaf)
	rootCmd.AddCommand(group)
	t.Cleanup(func() { rootCmd.RemoveCommand(group) })

	for _, value := range [][]string{{"--description", "--"}, {"--description=--"}, {"-c", "--"}, {"-c=--"}, {"-yc--"}} {
		for _, help := range []bool{false, true} {
			prefix := append([]string{"raw-scan", "alias"}, value...)
			args := append(slices.Clone(prefix), "-o=json", "--jq", ".")
			if help {
				args = append(args, "-yh")
			}
			args = append(args, "--", "--jq", "forwarded")
			raw := parseRawArgs(args, true)
			if raw.hasEnabledHelpFlag() != help || raw.flagValue("output") != "json" || raw.flagValue("jq") != "." {
				t.Errorf("wrong help, output or jq detection for %q", args)
			}
			if got := raw.commandTokens(); !slices.Equal(got, []string{"raw-scan", "leaf"}) {
				t.Errorf("extractCommandTokens(%q) = %q", args, got)
			}
		}
	}
	for _, args := range [][]string{
		{"raw-scan", "leaf", "--description", "--help"},
		{"raw-scan", "leaf", "-c", "--help"},
		{"raw-scan", "leaf", "-c-h"},
		{"raw-scan", "leaf", "--description", "-ojson"},
		{"raw-scan", "leaf", "--description", "--jq"},
	} {
		raw := parseRawArgs(args, true)
		if raw.hasEnabledHelpFlag() || raw.flagValue("output") != "" || raw.flagValue("jq") != "" {
			t.Errorf("treated a flag value as a flag in %q", args)
		}
	}
	for _, args := range [][]string{
		{"raw-scan", "--description", "--", "alias", "--help", "-o", "json"},
		{"raw-scan", "--description", "--config", "alias", "--help", "-o", "json"},
		{"--description", "--", "raw-scan", "alias", "--help", "-o", "json"},
	} {
		raw := parseRawArgs(args, true)
		if !raw.hasEnabledHelpFlag() || raw.flagValue("output") != "json" || raw.flagValue("config") != "" {
			t.Errorf("did not use the resolved leaf flags for %q", args)
		}
		if got := raw.commandTokens(); !slices.Equal(got, []string{"raw-scan", "leaf"}) {
			t.Errorf("extractCommandTokens(%q) = %q", args, got)
		}
	}
	if leaf.Flags().Changed("description") || leaf.Flags().Changed("output") {
		t.Fatal("raw scans changed the flags before Cobra parsed them")
	}
	if got := parseRawArgs([]string{"raw-scan", "leaf", "-", "-yo", "json", "positional"}, true).commandTokens(); !slices.Equal(got, []string{"raw-scan", "leaf", "-", "positional"}) {
		t.Errorf("did not preserve positionals around combined flags: %q", got)
	}
	if got := parseRawArgs([]string{"raw-scan", "alias", "positional"}, true).inferRequestedCommandID(); got != "raw-scan.leaf" {
		t.Errorf("inferred command ID = %q, want raw-scan.leaf", got)
	}
}

type errorRenderFlagsProbe struct{}

func (errorRenderFlagsProbe) Error() string {
	return fmt.Sprintf("required test flags: noColor=%t nonInteractive=%t", noColor, nonInteractive)
}

func TestNonFlagErrorPreservesEnvironmentFlags(t *testing.T) {
	const child = "AGR_TEST_ERROR_RENDER_FLAGS"
	if os.Getenv(child) == "1" {
		rootCmd.AddCommand(&cobra.Command{
			Use:  "probe",
			RunE: func(*cobra.Command, []string) error { return errorRenderFlagsProbe{} },
		})
		// Internal error details are only visible in debug diagnostics.
		os.Args = []string{"agr", "probe", "--no-color=false", "--non-interactive=false", "--debug"}
		Execute()
		t.Fatal("expected Execute to exit on a command error")
	}

	home := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestNonFlagErrorPreservesEnvironmentFlags$")
	cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home, child + "=1", "NO_COLOR=1", "AGR_NON_INTERACTIVE=1"}
	got, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(got), "noColor=true nonInteractive=true") || !strings.Contains(string(got), "Code: INTERNAL_ERROR") {
		t.Fatalf("error rendering lost environment overrides: %s (%v)", got, err)
	}
}

func TestParseRawArgsRecoversFlagErrors(t *testing.T) {
	leaf := &cobra.Command{Use: "raw-recovery"}
	leaf.Flags().String("description", "", "")
	leaf.Flags().BoolP("yes", "y", false, "")
	rootCmd.AddCommand(leaf)
	t.Cleanup(func() { rootCmd.RemoveCommand(leaf) })

	for _, tc := range []struct {
		name        string
		args        []string
		flags       []rawFlag
		positionals []string
	}{
		{name: "bad long syntax", args: []string{"---description", "-o", "json"}, flags: []rawFlag{{"output", "json"}}},
		{name: "unknown long flag", args: []string{"--not-a-flag", "positional", "-o=json", "--", "forwarded"}, flags: []rawFlag{{"output", "json"}}, positionals: []string{"positional"}},
		{name: "unknown shorthand", args: []string{"-foo"}},
		{name: "unknown shorthand after known one", args: []string{"-yfoo"}},
		{name: "missing long value", args: []string{"--output"}},
		{name: "missing short value", args: []string{"-yo"}},
		{name: "known flag consumes dash-prefixed value", args: []string{"--description", "-foo", "---bad", "-o", "json"}, flags: []rawFlag{{"description", "-foo"}, {"output", "json"}}},
		{name: "valid clusters retain order", args: []string{"-otext", "---bad", "-yo", "json", "-h=false", "--", "-ondjson"}, flags: []rawFlag{{"output", "text"}, {"yes", "true"}, {"output", "json"}, {"help", "false"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{leaf.Name()}, tc.args...)
			if raw := parseRawArgs(args, false); raw.parseErr == nil {
				t.Error("strict parsing accepted invalid arguments")
			}
			raw := parseRawArgs(args, true)
			if raw.target != leaf || raw.findErr != nil {
				t.Fatalf("command lookup = %q, %v, want %q without error", canonicalCommandID(raw.target), raw.findErr, leaf.Name())
			}
			if raw.parseErr == nil {
				t.Error("recovery lost the original parse error")
			}
			if !slices.Equal(raw.flags, tc.flags) || !slices.Equal(raw.positionals, tc.positionals) {
				t.Errorf("recovered flags=%v positionals=%q, want flags=%v positionals=%q", raw.flags, raw.positionals, tc.flags, tc.positionals)
			}
		})
	}
}

func TestRemovedSessionSpaceMigrationHint(t *testing.T) {
	root := &cobra.Command{Use: "agr"}
	err := fmt.Errorf("unknown command %q for %q", "session-space", "agr")
	hint := commandSpecificUsageHint(root, err)
	if !strings.Contains(hint, "agr session space") {
		t.Fatalf("migration hint absent: %q", hint)
	}
	if hint := commandSpecificUsageHint(root, fmt.Errorf("unknown command %q for %q", "not-a-command", "agr")); hint != "" {
		t.Fatalf("migration hint leaked to another command: %q", hint)
	}
}

func TestFindHelpTopic(t *testing.T) {
	rootCmd.InitDefaultHelpCmd()
	target, err := findHelpTopic(rootCmd, []string{"help"})
	if err != nil || target.Name() != "help" {
		t.Fatalf("help help did not resolve help command: target=%v err=%v", target, err)
	}
	_, err = findHelpTopic(rootCmd, []string{"not-a-command"})
	if err == nil || !strings.Contains(err.Error(), "Unknown help topic [not-a-command]") {
		t.Fatalf("unexpected error resolving unknown help topic: %v", err)
	}
}

func TestConfigCommandRejectsUnknownSubcommandArgument(t *testing.T) {
	if err := configCmd.Args(configCmd, []string{"nope"}); err == nil {
		t.Fatal("expected config command to reject extra args")
	}
}

func TestInferRequestedCommandID(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{args: []string{}, want: "agr"},
		{args: []string{"instance", "list", "-o", "json"}, want: "instance.list"},
		{args: []string{"instnace", "list", "-o", "json"}, want: "instnace.list"},
		{args: []string{"help", "instance", "list", "-o", "json"}, want: "help"},
	}

	for _, tc := range cases {
		if got := parseRawArgs(tc.args, true).inferRequestedCommandID(); got != tc.want {
			t.Fatalf("inferRequestedCommandID(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestIsNDJSONAllowedCommand(t *testing.T) {
	root := &cobra.Command{Use: "agr"}
	instance := &cobra.Command{Use: "instance"}
	code := &cobra.Command{Use: "code"}
	run := &cobra.Command{Use: "run"}
	exec := &cobra.Command{Use: "exec"}
	tool := &cobra.Command{Use: "tool"}
	toolExec := &cobra.Command{Use: "exec"}

	root.AddCommand(instance, tool)
	instance.AddCommand(code, exec)
	code.AddCommand(run)
	tool.AddCommand(toolExec)

	if !isNDJSONAllowedCommand(run) {
		t.Fatal("expected instance.code.run to allow ndjson")
	}
	if !isNDJSONAllowedCommand(exec) {
		t.Fatal("expected instance.exec to allow ndjson")
	}
	if isNDJSONAllowedCommand(toolExec) {
		t.Fatal("expected tool.exec to reject ndjson")
	}
}
