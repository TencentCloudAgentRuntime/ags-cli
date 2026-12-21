package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
)

// Start with a pristine process root, independent of test order. All calls
// within a sequence share the same registry, Cobra tree and configuration.
func withFreshCLI(t *testing.T, check func()) {
	t.Helper()
	if os.Getenv("AGR_LAZY_TEST") != t.Name() {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+strings.ReplaceAll(t.Name(), "/", "$/^")+"$")
		home := t.TempDir()
		child.Env = []string{"AGR_LAZY_TEST=" + t.Name(), "HOME=" + home, "USERPROFILE=" + home, "AGR_NON_INTERACTIVE=1", "GORACE=atexit_sleep_ms=0"}
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	registry, err := commands.Registry()
	if err != nil {
		t.Fatal(err)
	}
	if err = AttachCommandRegistry(registry); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestFullCommandTreeMaterializesCleanly(t *testing.T) {
	withFreshCLI(t, func() {
		if _, err := cmdtree.Build(commandRegistry, command.Deps{}, cmdtree.Options{}); err != nil {
			t.Fatal(err)
		}
		if err := MaterializeAll(); err != nil {
			t.Fatal(err)
		}
		for def := range commandRegistry.All() {
			cmd, rest, err := rootCmd.Find(def.Spec.Path)
			if err != nil || len(rest) != 0 || cmd.RunE == nil || cmd.Args == nil || cmd.Annotations["agr.command.id"] != def.Spec.ID {
				t.Fatalf("incomplete command %s: %v", def.Spec.ID, err)
			}
			flags := cmd.Flags()
			if flags.Lookup("help") == nil {
				t.Fatalf("completion missing --help for %s", def.Spec.ID)
			}
			if err := materialize(cmd); err != nil || cmd.Flags() != flags {
				t.Fatalf("non-idempotent materialization of %s: %v", def.Spec.ID, err)
			}
		}
	})
}

func TestLazyCommandMaterialization(t *testing.T) {
	for _, tc := range []struct{ name, args, want string }{
		{"version", "--version", ""},
		{"group", "instance --help", ""},
		{"completionHelp", "completion --help", ""},
		{"leaf", "instance list --help", "instance.list"},
		{"alias", "i -h ls -o json", "instance.list"},
		{"topic", "help i ls", "instance.list"},
		{"jsonTopic", "help instance list -o json", "instance.list"},
		{"schema", "schema i.ls -o json", ""},
		{"explain", "explain INVALID_USAGE -o json", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withFreshCLI(t, func() {
				os.Args = append([]string{"agr"}, strings.Fields(tc.args)...)
				Execute()
				var got []string
				for def := range commandRegistry.All() {
					cmd, _, err := rootCmd.Find(def.Spec.Path)
					if err != nil {
						t.Fatal(err)
					}
					if cmd.RunE != nil || cmd.Args != nil || cmd.HasFlags() {
						got = append(got, def.Spec.ID)
					}
				}
				if strings.Join(got, ",") != tc.want {
					t.Fatalf("%s materialized %v, want %q", tc.args, got, tc.want)
				}
				if tc.name != "explain" && rootCatalog.snapshot != nil {
					t.Fatal("single command populated the full schema catalog")
				}
			})
		})
	}
}

func TestSameProcessCommandSequence(t *testing.T) {
	withFreshCLI(t, func() {
		var stdout, stderr bytes.Buffer
		SetIOStreams(&iostreams.IOStreams{In: strings.NewReader(""), Out: &stdout, ErrOut: &stderr})
		rootCmd.SetOut(&stdout)
		rootCmd.SetErr(&stderr)
		run := func(args string, code int, want string) {
			t.Helper()
			stdout.Reset()
			stderr.Reset()
			os.Args = append([]string{"agr"}, strings.Fields(args)...)
			if got := execute(); got != code || !strings.Contains(stdout.String(), want) || stderr.Len() != 0 {
				t.Fatalf("%s: exit %d, stdout %.300q stderr %.300q", args, got, stdout.String(), stderr.String())
			}
		}
		run("instance list --generate-skeleton --limit 3 -o json", 0, `"Command":"instance.list"`)
		run("tool create --generate-skeleton", 0, `"ClientToken": ""`)
		run("i ls -h", 0, "--limit")
		if previousCommand.Flags().Changed("limit") {
			t.Fatal("prior --limit leaked into alias")
		}
		run("schema i.ls -o json", 0, `"ResolvedFrom":"i.ls"`)
		run("instance list --bogus -o json", 2, "unknown flag: --bogus")
		run("--version", 0, "agr version ")
		t.Setenv("AGR_OUTPUT", "json")
		run("--version", 0, `"Command":"version"`)
		t.Setenv("AGR_OUTPUT", "")
		dir := filepath.Join(os.Getenv("HOME"), ".agr")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, format := range []string{"json", "text"} {
			if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("output = \""+format+"\"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			want := "agr version "
			if format == "json" {
				want = `"Command":"version"`
			}
			run("--version", 0, want)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		rootCmd.SetContext(ctx)
		run("instance list --generate-skeleton", 0, `"InstanceIds": []`)
		if previousCommand.Context() != ctx {
			t.Fatal("reused leaf lost the root context")
		}
	})
}
