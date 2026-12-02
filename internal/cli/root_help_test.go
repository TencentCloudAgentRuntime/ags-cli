package cli

import (
	"fmt"
	"os"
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
		if got := hasEnabledHelpFlag(tc.args); got != tc.want {
			t.Errorf("hasEnabledHelpFlag(%q) = %t, want %t", tc.args, got, tc.want)
		}
	}
	rootCmd.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if flag.NoOptDefVal != "" {
			return
		}
		for _, name := range []string{"--" + flag.Name, "-" + flag.Shorthand} {
			if name != "-" && hasEnabledHelpFlag([]string{name, "--help"}) {
				t.Errorf("%s consumed --help as a value, but it still enabled help", name)
			}
		}
	})
}

func TestRawHelpAndOutputFlagsRespectArgumentBoundaries(t *testing.T) {
	oldArgs := os.Args
	t.Cleanup(func() { os.Args = oldArgs })
	os.Args = []string{"agr", "--jq", "-ojson", "status", "--", "--output", "json"}
	if hasRawOutputFlag("json") {
		t.Fatal("raw output detection accepted a flag value or a forwarded argument")
	}
	os.Args = []string{"agr", "status", "-ojson", "--", "--jq", "invalid["}
	if !hasRawOutputFlag("json") || hasRawFlag("jq") {
		t.Fatal("raw flag detection did not respect --")
	}
	args := []string{"--region", "--help", "status", "--help=true", "-o", "json", "--jq", ".", "--", "--help=false", "-ojson"}
	want := []string{"--region", "--help", "status", "--", "--help=false", "-ojson"}
	if got := stripHelpAndOutputFlags(args); !slices.Equal(got, want) {
		t.Errorf("stripHelpAndOutputFlags(%q) = %q, want %q", args, got, want)
	}
}

func TestRawFlagsUseTargetCommandFlags(t *testing.T) {
	group := &cobra.Command{Use: "raw-scan"}
	leaf := &cobra.Command{Use: "leaf", Aliases: []string{"alias"}}
	leaf.Flags().StringP("description", "c", "", "")
	leaf.Flags().BoolP("yes", "y", false, "")
	group.AddCommand(leaf)
	rootCmd.AddCommand(group)
	t.Cleanup(func() { rootCmd.RemoveCommand(group) })

	oldArgs := os.Args
	t.Cleanup(func() { os.Args = oldArgs })
	for _, value := range [][]string{{"--description", "--"}, {"--description=--"}, {"-c", "--"}, {"-c=--"}, {"-yc--"}} {
		for _, help := range []bool{false, true} {
			prefix := append([]string{"raw-scan", "alias"}, value...)
			args := append(slices.Clone(prefix), "-o=json", "--jq", ".")
			if help {
				args = append(args, "-yh")
			}
			args = append(args, "--", "--jq", "forwarded")
			os.Args = append([]string{"agr"}, args...)
			if hasEnabledHelpFlag(args) != help || !hasRawOutputFlag("json") || !hasRawFlag("jq") {
				t.Errorf("wrong help, output or jq detection for %q", args)
			}
			if got := extractCommandTokens(args); !slices.Equal(got, []string{"raw-scan", "alias"}) {
				t.Errorf("extractCommandTokens(%q) = %q", args, got)
			}
			if help {
				prefix = append(prefix, "-y") // Preserve the other shorthand in -yh.
			}
			want := append(prefix, "--", "--jq", "forwarded")
			if got := stripHelpAndOutputFlags(args); !slices.Equal(got, want) {
				t.Errorf("stripHelpAndOutputFlags(%q) = %q, want %q", args, got, want)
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
		os.Args = append([]string{"agr"}, args...)
		if hasEnabledHelpFlag(args) || hasRawOutputFlag("json") || hasRawFlag("jq") {
			t.Errorf("treated a flag value as a flag in %q", args)
		}
	}
	if got := extractCommandTokens([]string{"raw-scan", "leaf", "-", "-yo", "json", "positional"}); !slices.Equal(got, []string{"raw-scan", "leaf", "-", "positional"}) {
		t.Errorf("did not preserve positionals around combined flags: %q", got)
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

func TestExplicitHelpTopicAllowsHelpCommand(t *testing.T) {
	if err := explicitHelpTopicError([]string{"help", "help"}); err != nil {
		t.Fatalf("help help returned error: %v", err)
	}
	if err := explicitHelpTopicError([]string{"help", "help", "-o", "json"}); err != nil {
		t.Fatalf("help help -o json returned error: %v", err)
	}
}

func TestExplicitHelpTopicRejectsUnknownCommand(t *testing.T) {
	err := explicitHelpTopicError([]string{"help", "not-a-command"})
	if err == nil {
		t.Fatal("expected unknown help topic error")
	}
	if !strings.Contains(err.Error(), "Unknown help topic [not-a-command]") {
		t.Fatalf("unexpected error: %v", err)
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
		if got := inferRequestedCommandID(tc.args); got != tc.want {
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
