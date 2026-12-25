package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"go.yaml.in/yaml/v3"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/clouderror"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func TestTencentAGSSkillAssets(t *testing.T) {
	testchannel.Isolated(t, testTencentAGSSkillAssets, apimeta.Stable)
}

func testTencentAGSSkillAssets(t *testing.T) {
	root := materializedContractRoot(t)
	skillDir := filepath.Join("..", "..", "skills", "tencent-ags")

	if err := validateSkillFrontmatter(skillDir); err != nil {
		t.Errorf("SKILL.md frontmatter validation failed: %v", err)
	}
	if err := validateSkillReferenceIndex(skillDir); err != nil {
		t.Errorf("references/INDEX.md validation failed: %v", err)
	}
	checked, errs := validateSkillAGRCommands(root, skillDir)
	for _, err := range errs {
		t.Errorf("agr command validation failed: %v", err)
	}
	if checked == 0 {
		t.Error("expected at least one agr command reference in skills/tencent-ags")
	}
}

func TestSkillValidatorsRejectSyntheticFailures(t *testing.T) {
	testchannel.Isolated(t, testSkillValidatorsRejectSyntheticFailures, apimeta.Stable)
}

func testSkillValidatorsRejectSyntheticFailures(t *testing.T) {
	root := materializedContractRoot(t)

	writeFixture := func(t *testing.T, files map[string]string) string {
		t.Helper()
		dir := t.TempDir()
		for rel, content := range files {
			full := filepath.Join(dir, rel)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", full, err)
			}
			if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
				t.Fatalf("write %s: %v", full, err)
			}
		}
		return dir
	}

	validFiles := func() map[string]string {
		return map[string]string{
			"SKILL.md": strings.Join([]string{
				"---",
				"name: tencent-ags",
				"description: >-",
				"  Tencent Cloud Agent Runtime workflow for agr CLI.",
				"---",
				"",
				"# Test Skill",
				"",
				"Run `command -v agr`, `agr status -o json`, and `agr <command> --generate-skeleton`.",
				"Read [references/INDEX.md](references/INDEX.md).",
				"",
			}, "\n"),
			"references/INDEX.md": strings.Join([]string{
				"# Index",
				"",
				"- [topic.md](topic.md) — Core topic.",
				"",
			}, "\n"),
			"references/topic.md": strings.Join([]string{
				"# Topic",
				"",
				"Check `agr schema tool.create -o json` and `agr explain FailedOperation.ContainerStart`.",
				"",
				"```bash",
				"# comment ignored",
				"agr instance exec ins-123 \\",
				"  --user root -- ls -la",
				"agr instance delete ins-123 --wait --ignore-not-found && agr tool delete sdt-123 --wait",
				"```",
				"",
			}, "\n"),
		}
	}

	t.Run("valid synthetic skill passes", func(t *testing.T) {
		dir := writeFixture(t, validFiles())
		if err := validateSkillFrontmatter(dir); err != nil {
			t.Fatalf("expected valid frontmatter, got: %v", err)
		}
		if err := validateSkillReferenceIndex(dir); err != nil {
			t.Fatalf("expected valid index, got: %v", err)
		}
		checked, errs := validateSkillAGRCommands(root, dir)
		if len(errs) > 0 {
			t.Fatalf("expected valid commands, got: %v", errs)
		}
		if checked != 7 {
			t.Fatalf("checked = %d, want 7", checked)
		}
	})

	frontmatterCases := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name:    "missing frontmatter delimiters",
			content: "# No frontmatter\n",
			wantErr: "YAML frontmatter",
		},
		{
			name:    "unquoted colon YAML syntax error",
			content: "---\nname: tencent-ags\ndescription: AGS: broken mapping value\n---\n\n[references/INDEX.md](references/INDEX.md)\n",
			wantErr: "parse SKILL.md frontmatter YAML",
		},
		{
			name:    "unquoted plain scalar colon hazard",
			content: "---\nname: tencent-ags\ndescription: Fetch https://example.com for docs\n---\n\n[references/INDEX.md](references/INDEX.md)\n",
			wantErr: "unquoted colon",
		},
		{
			name:    "wrong skill name",
			content: "---\nname: wrong-name\ndescription: \"Valid description\"\n---\n\n[references/INDEX.md](references/INDEX.md)\n",
			wantErr: "name must be \"tencent-ags\"",
		},
		{
			name:    "empty description",
			content: "---\nname: tencent-ags\ndescription: \"   \"\n---\n\n[references/INDEX.md](references/INDEX.md)\n",
			wantErr: "description must be non-empty",
		},
		{
			name:    "disable-model-invocation set true",
			content: "---\nname: tencent-ags\ndescription: \"Valid description\"\ndisable-model-invocation: true\n---\n\n[references/INDEX.md](references/INDEX.md)\n",
			wantErr: "model-invoked",
		},
		{
			name:    "hardcoded individual reference filename in SKILL.md",
			content: "---\nname: tencent-ags\ndescription: \"Valid description\"\n---\n\nSee [references/INDEX.md](references/INDEX.md) and [custom](references/custom-image.md).\n",
			wantErr: "SKILL.md line 6 must not hardcode individual reference file",
		},
		{
			name:    "hardcoded individual reference filename in inline code in SKILL.md",
			content: "---\nname: tencent-ags\ndescription: \"Valid description\"\n---\n\nSee [references/INDEX.md](references/INDEX.md) and `references/triage.md`.\n",
			wantErr: "SKILL.md line 6 must not hardcode individual reference file",
		},
	}
	for _, tc := range frontmatterCases {
		t.Run("frontmatter/"+tc.name, func(t *testing.T) {
			files := validFiles()
			files["SKILL.md"] = tc.content
			dir := writeFixture(t, files)
			err := validateSkillFrontmatter(dir)
			if err == nil {
				t.Fatalf("expected frontmatter error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}

	indexCases := []struct {
		name    string
		mutate  func(map[string]string)
		wantErr string
	}{
		{
			name: "orphan reference file",
			mutate: func(files map[string]string) {
				files["references/orphan.md"] = "# Orphan\n"
			},
			wantErr: "orphan",
		},
		{
			name: "broken link in INDEX.md",
			mutate: func(files map[string]string) {
				files["references/INDEX.md"] += "- [missing.md](missing.md) — Does not exist.\n"
			},
			wantErr: "broken link",
		},
		{
			name: "duplicate link in INDEX.md",
			mutate: func(files map[string]string) {
				files["references/INDEX.md"] += "- [topic.md](topic.md) — Duplicate.\n"
			},
			wantErr: "duplicate link",
		},
		{
			name: "absolute path to existing index",
			mutate: func(files map[string]string) {
				files["SKILL.md"] += "[idx](/references/INDEX.md)\n"
			},
			wantErr: "SKILL.md line 11: link \"/references/INDEX.md\" must be relative",
		},
		{
			name: "broken relative link inside reference doc",
			mutate: func(files map[string]string) {
				files["references/topic.md"] += "\nSee [gone](gone.md).\n"
			},
			wantErr: "broken relative link",
		},
	}
	for _, tc := range indexCases {
		t.Run("index/"+tc.name, func(t *testing.T) {
			files := validFiles()
			tc.mutate(files)
			dir := writeFixture(t, files)
			err := validateSkillReferenceIndex(dir)
			if err == nil {
				t.Fatalf("expected index error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}

	t.Run("flags placeholder does not declare a positional argument", func(t *testing.T) {
		synthetic := &cobra.Command{Use: "agr"}
		leaf := &cobra.Command{Use: "check [flags]", Run: func(*cobra.Command, []string) {}}
		leaf.Flags().Int("count", 0, "")
		leaf.Flags().String("input", "", "")
		synthetic.AddCommand(leaf)
		if err := validateAGRInvocation(synthetic, "agr check --count -1 --input -"); err != nil {
			t.Fatal(err)
		}
		for _, raw := range []string{"agr check extra", "agr check --count 1 extra", "agr check -- extra"} {
			if err := validateAGRInvocation(synthetic, raw); err == nil || !strings.Contains(err.Error(), "unexpected subcommand or argument") {
				t.Errorf("%q: expected unexpected argument error, got %v", raw, err)
			}
		}
	})

	t.Run("only shell fences contribute commands", func(t *testing.T) {
		check := func(tags []string, want ...agrInvocation) {
			t.Helper()
			for _, tag := range tags {
				doc := "```" + tag + "\nagr bogus\n```\nRun `agr status`."
				if got := extractAGRInvocations("topic.md", doc); !slices.Equal(got, want) {
					t.Errorf("fence %q: got %v, want %v", tag, got, want)
				}
			}
		}
		inside := agrInvocation{file: "topic.md", line: 2, raw: "agr bogus"}
		after := agrInvocation{file: "topic.md", line: 4, raw: "agr status"}
		check([]string{"", "sh", "bash", "zsh", "shell", "console", "BASH title=example"}, inside, after)
		check([]string{
			"json", "yaml", "yml", "python", "py", "dockerfile", "toml", "dotenv", "text", "txt",
			"http", "markdown", "md", "js", "ts", "javascript", "typescript", "go", "unknown",
		}, after)
	})

	t.Run("known explain targets", func(t *testing.T) {
		for _, code := range []string{
			"<code>", "<error-code>", "exit-codes", "INVALID_USAGE", "auth_failed", "255",
			"DATA_PLANE_UNAVAILABLE", "ClientError.NetworkError", "AuthFailure.Registry",
		} {
			if err := validateAGRInvocation(root, "agr explain -o json "+code); err != nil {
				t.Errorf("explain %q: %v", code, err)
			}
		}
	})

	commandCases := []struct {
		name    string
		snippet string
		wantErr string
	}{
		{
			name:    "unknown top-level command",
			snippet: "Run `agr nonexistent`.\n",
			wantErr: "unknown agr command",
		},
		{
			name:    "unknown nested subcommand",
			snippet: "Run `agr instance logs ins-123`.\n",
			wantErr: "unknown subcommand",
		},
		{
			name:    "unknown subcommand in fenced code block",
			snippet: "```bash\nagr apikey verify key-123\n```\n",
			wantErr: "unknown subcommand",
		},
		{
			name:    "unknown agr schema target",
			snippet: "Inspect `agr schema tool.nonexistent -o json`.\n",
			wantErr: "unknown schema target",
		},
		{
			name:    "unknown agr api call action",
			snippet: "Run `agr api call DescribeBogus --request '{}' -o json`.\n",
			wantErr: "unknown API action",
		},
		{
			name:    "unknown CLI explain code",
			snippet: "Run `agr explain NOT_A_REAL_ERROR_CODE`.\n",
			wantErr: "unknown explain target",
		},
		{
			name:    "misspelled cloud explain subcode",
			snippet: "Run `agr explain AuthFailure.Regsitry -o json`.\n",
			wantErr: "unknown explain target",
		},
		{
			name:    "unknown explain target after flags",
			snippet: "Run `agr explain -o json NotARealFamily.Missing`.\n",
			wantErr: "unknown explain target",
		},
		{
			name:    "flag consumed as long flag value",
			snippet: "Run `agr instance debug --tool-id --not-a-real-flag`.\n",
			wantErr: "requires a value before \"--not-a-real-flag\"",
		},
		{
			name:    "flag consumed as short flag value",
			snippet: "Run `agr status -o -x`.\n",
			wantErr: "requires a value before \"-x\"",
		},
		{
			name:    "triple backtick inline command",
			snippet: "```agr bogus```\n",
			wantErr: "unknown agr command",
		},
		{
			name:    "inline triple backticks do not hide following commands",
			snippet: "```agr status```\nRun `agr bogus`.\n",
			wantErr: "references/topic.md:4:",
		},
		{
			name:    "unknown subcommand inside inline substitution",
			snippet: "Check `id=$(agr instance bogus --tool-id sdt-123)`.\n",
			wantErr: "unknown subcommand",
		},
		{
			name:    "unknown command in inline substitution pipeline",
			snippet: "Check `id=$(agr bogus -o json | jq .id)`.\n",
			wantErr: "unknown agr command",
		},
		{
			name:    "unknown flag on valid command",
			snippet: "Run `agr instance debug --not-a-real-flag`.\n",
			wantErr: "unknown flag",
		},
		{
			name:    "bare command group without subcommand",
			snippet: "Run `agr tool`.\n",
			wantErr: "command group",
		},
		{
			name:    "stray subcommand on zero-arg leaf command",
			snippet: "Run `agr doctor check`.\n",
			wantErr: "unexpected subcommand or argument",
		},
		{
			name:    "unknown subcommand inside shell substitution",
			snippet: "```bash\nid=$(agr instance bogus --tool-id sdt-123)\n```\n",
			wantErr: "unknown subcommand",
		},
	}
	for _, tc := range commandCases {
		t.Run("command/"+tc.name, func(t *testing.T) {
			files := validFiles()
			files["references/topic.md"] = "# Topic\n\n" + tc.snippet
			dir := writeFixture(t, files)
			_, errs := validateSkillAGRCommands(root, dir)
			if len(errs) == 0 {
				t.Fatalf("expected command error containing %q, got none", tc.wantErr)
			}
			joined := joinErrors(errs)
			if !strings.Contains(joined, tc.wantErr) {
				t.Fatalf("errors = %q, want substring %q", joined, tc.wantErr)
			}
		})
	}
}

func materializedContractRoot(t *testing.T) *cobra.Command {
	t.Helper()
	root := contractRoot()
	root.InitDefaultHelpCmd()
	if err := cli.MaterializeAll(); err != nil {
		t.Fatalf("materialize command tree: %v", err)
	}
	return root
}

func validateSkillFrontmatter(skillDir string) error {
	skillPath := filepath.Join(skillDir, "SKILL.md")
	raw, err := os.ReadFile(skillPath)
	if err != nil {
		return fmt.Errorf("read SKILL.md: %w", err)
	}
	frontmatter, body, err := splitYAMLFrontmatter(string(raw))
	if err != nil {
		return err
	}

	// Keep YAML diagnostics and body references on their original SKILL.md lines.
	bodyOffset := strings.Count(frontmatter, "\n") + 3 // Last YAML line and both delimiters.
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte("---\n"+frontmatter), &doc); err != nil {
		return fmt.Errorf("parse SKILL.md frontmatter YAML: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("SKILL.md frontmatter must be a YAML mapping")
	}

	mapping := doc.Content[0]
	seenKeys := make(map[string]bool, len(mapping.Content)/2)
	nodes := make(map[string]*yaml.Node, len(mapping.Content)/2)
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		keyNode := mapping.Content[i]
		valNode := mapping.Content[i+1]
		if keyNode.Kind != yaml.ScalarNode {
			return fmt.Errorf("SKILL.md frontmatter key at line %d must be a scalar", keyNode.Line)
		}
		if seenKeys[keyNode.Value] {
			return fmt.Errorf("duplicate frontmatter key %q", keyNode.Value)
		}
		seenKeys[keyNode.Value] = true
		nodes[keyNode.Value] = valNode
		if valNode.Kind == yaml.ScalarNode && valNode.Style == 0 && strings.Contains(valNode.Value, ":") {
			return fmt.Errorf("frontmatter key %q contains an unquoted colon; quote it or use a YAML block scalar (>-)", keyNode.Value)
		}
	}

	nameNode, ok := nodes["name"]
	if !ok || nameNode.Kind != yaml.ScalarNode || strings.TrimSpace(nameNode.Value) != "tencent-ags" {
		return fmt.Errorf("SKILL.md frontmatter name must be \"tencent-ags\"")
	}
	descNode, ok := nodes["description"]
	if !ok || descNode.Kind != yaml.ScalarNode || strings.TrimSpace(descNode.Value) == "" {
		return fmt.Errorf("SKILL.md frontmatter description must be non-empty")
	}
	if disableNode, ok := nodes["disable-model-invocation"]; ok && strings.EqualFold(strings.TrimSpace(disableNode.Value), "true") {
		return fmt.Errorf("SKILL.md must be model-invoked (disable-model-invocation cannot be true)")
	}

	links := extractMarkdownLinks(body)
	hasIndexPointer := false
	for _, link := range links {
		target := stripLinkFragment(link.target)
		if isExternalURL(target) || target == "" {
			continue
		}
		cleaned := filepath.ToSlash(filepath.Clean(target))
		if cleaned == "references/INDEX.md" {
			hasIndexPointer = true
			continue
		}
		if strings.HasPrefix(cleaned, "references/") && strings.HasSuffix(cleaned, ".md") {
			return fmt.Errorf("SKILL.md line %d must not hardcode individual reference file %q; point to references/INDEX.md instead", bodyOffset+link.line, target)
		}
	}
	if !hasIndexPointer {
		return fmt.Errorf("SKILL.md must point to references/INDEX.md")
	}
	if badRef, lineNum := findHardcodedReferenceFile(body); badRef != "" {
		return fmt.Errorf("SKILL.md line %d must not hardcode individual reference file %q; point to references/INDEX.md instead", bodyOffset+lineNum, badRef)
	}
	return nil
}

func findHardcodedReferenceFile(body string) (string, int) {
	lineNum := 0
	for line := range strings.SplitSeq(body, "\n") {
		lineNum++
		rest := line
		for {
			idx := strings.Index(rest, "references/")
			if idx < 0 {
				break
			}
			tail := rest[idx+len("references/"):]
			end := 0
			for end < len(tail) {
				c := tail[end]
				if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
					end++
					continue
				}
				break
			}
			name := tail[:end]
			if strings.HasSuffix(name, ".md") && name != "INDEX.md" {
				return "references/" + name, lineNum
			}
			rest = tail[end:]
		}
	}
	return "", 0
}

func splitYAMLFrontmatter(content string) (string, string, error) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	rest, ok := strings.CutPrefix(normalized, "---\n")
	if !ok {
		return "", "", fmt.Errorf("SKILL.md must start with YAML frontmatter delimited by ---")
	}
	frontmatter, body, found := strings.Cut(rest, "\n---\n")
	if !found {
		trimmed, ok := strings.CutSuffix(rest, "\n---")
		if !ok {
			return "", "", fmt.Errorf("SKILL.md is missing closing YAML frontmatter delimiter ---")
		}
		return trimmed, "", nil
	}
	return frontmatter, body, nil
}

func validateSkillReferenceIndex(skillDir string) error {
	refsDir := filepath.Join(skillDir, "references")
	entries, err := os.ReadDir(refsDir)
	if err != nil {
		return fmt.Errorf("read references directory: %w", err)
	}

	actualFiles := make(map[string]bool)
	hasIndex := false
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			return fmt.Errorf("unexpected subdirectory %q in references/", name)
		}
		if !strings.HasSuffix(name, ".md") {
			return fmt.Errorf("unexpected non-markdown file %q in references/", name)
		}
		if name == "INDEX.md" {
			hasIndex = true
			continue
		}
		actualFiles[name] = true
	}
	if !hasIndex {
		return fmt.Errorf("missing references/INDEX.md")
	}
	if len(actualFiles) == 0 {
		return fmt.Errorf("references/ must contain at least one reference markdown file besides INDEX.md")
	}

	indexPath := filepath.Join(refsDir, "INDEX.md")
	indexRaw, err := os.ReadFile(indexPath)
	if err != nil {
		return fmt.Errorf("read references/INDEX.md: %w", err)
	}

	linkedFiles := make(map[string]bool)
	for _, link := range extractMarkdownLinks(string(indexRaw)) {
		target := stripLinkFragment(link.target)
		if isExternalURL(target) || target == "" {
			continue
		}
		cleaned := filepath.ToSlash(filepath.Clean(target))
		if strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/") {
			return fmt.Errorf("references/INDEX.md line %d: link %q must point directly to a sibling .md file", link.line, link.target)
		}
		if cleaned == "INDEX.md" {
			return fmt.Errorf("references/INDEX.md line %d: self-link to INDEX.md is not allowed", link.line)
		}
		if !strings.HasSuffix(cleaned, ".md") {
			return fmt.Errorf("references/INDEX.md line %d: link %q must target a .md file", link.line, link.target)
		}
		if linkedFiles[cleaned] {
			return fmt.Errorf("references/INDEX.md line %d: duplicate link to %q", link.line, cleaned)
		}
		if !actualFiles[cleaned] {
			return fmt.Errorf("references/INDEX.md line %d: broken link to missing file %q", link.line, cleaned)
		}
		linkedFiles[cleaned] = true
	}

	for _, name := range slices.Sorted(maps.Keys(actualFiles)) {
		if !linkedFiles[name] {
			return fmt.Errorf("orphan reference file references/%s is not linked in references/INDEX.md", name)
		}
		raw, err := os.ReadFile(filepath.Join(refsDir, name))
		if err != nil {
			return fmt.Errorf("read references/%s: %w", name, err)
		}
		if strings.TrimSpace(string(raw)) == "" {
			return fmt.Errorf("reference file references/%s must not be empty", name)
		}
	}

	// Verify all relative Markdown links across SKILL.md and references/*.md resolve within skillDir.
	allDocs := []string{filepath.Join(skillDir, "SKILL.md")}
	for _, name := range slices.Sorted(maps.Keys(actualFiles)) {
		allDocs = append(allDocs, filepath.Join(refsDir, name))
	}
	absSkillDir, err := filepath.Abs(skillDir)
	if err != nil {
		return err
	}
	for _, docPath := range allDocs {
		raw, err := os.ReadFile(docPath)
		if err != nil {
			return err
		}
		relDoc, _ := filepath.Rel(skillDir, docPath)
		for _, link := range extractMarkdownLinks(string(raw)) {
			target := stripLinkFragment(link.target)
			if isExternalURL(target) || target == "" {
				continue
			}
			if strings.HasPrefix(target, "/") {
				return fmt.Errorf("%s line %d: link %q must be relative", filepath.ToSlash(relDoc), link.line, link.target)
			}
			resolved, err := filepath.Abs(filepath.Join(filepath.Dir(docPath), target))
			if err != nil {
				return err
			}
			relTarget, err := filepath.Rel(absSkillDir, resolved)
			if err != nil || strings.HasPrefix(relTarget, "..") {
				return fmt.Errorf("%s line %d: relative link %q escapes skill directory", filepath.ToSlash(relDoc), link.line, link.target)
			}
			info, err := os.Stat(resolved)
			if err != nil || info.IsDir() {
				return fmt.Errorf("%s line %d: broken relative link %q", filepath.ToSlash(relDoc), link.line, link.target)
			}
		}
	}
	return nil
}

type markdownLink struct {
	line   int
	target string
}

func extractMarkdownLinks(content string) []markdownLink {
	var links []markdownLink
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	var fence markdownFence

	lineNum := 0
	for line := range strings.SplitSeq(normalized, "\n") {
		lineNum++
		trimmed := strings.TrimSpace(line)
		if fence.toggle(trimmed) || fence.marker != "" {
			continue
		}
		stripped := stripInlineCodeSpans(line)
		for i := 0; i < len(stripped); i++ {
			if stripped[i] != '[' {
				continue
			}
			// Ignore image syntax ![alt](url).
			if i > 0 && stripped[i-1] == '!' {
				continue
			}
			closeBracket := strings.IndexByte(stripped[i+1:], ']')
			if closeBracket < 0 {
				break
			}
			afterBracket := i + 1 + closeBracket + 1
			if afterBracket >= len(stripped) || stripped[afterBracket] != '(' {
				continue
			}
			closeParen := strings.IndexByte(stripped[afterBracket+1:], ')')
			if closeParen < 0 {
				continue
			}
			rawTarget := strings.TrimSpace(stripped[afterBracket+1 : afterBracket+1+closeParen])
			if target, _, ok := strings.Cut(rawTarget, " "); ok {
				rawTarget = target
			}
			rawTarget = strings.TrimPrefix(strings.TrimSuffix(rawTarget, ">"), "<")
			links = append(links, markdownLink{line: lineNum, target: rawTarget})
			i = afterBracket + 1 + closeParen
		}
	}
	return links
}

func stripInlineCodeSpans(line string) string {
	var out strings.Builder
	out.Grow(len(line))
	for i := 0; i < len(line); {
		if line[i] != '`' {
			out.WriteByte(line[i])
			i++
			continue
		}
		ticks := 0
		for i+ticks < len(line) && line[i+ticks] == '`' {
			ticks++
		}
		marker := strings.Repeat("`", ticks)
		end := strings.Index(line[i+ticks:], marker)
		if end < 0 {
			out.WriteString(line[i:])
			break
		}
		i += ticks + end + ticks
	}
	return out.String()
}

func stripLinkFragment(target string) string {
	target, _, _ = strings.Cut(target, "#")
	target, _, _ = strings.Cut(target, "?")
	return strings.TrimSpace(target)
}

func isExternalURL(target string) bool {
	return strings.HasPrefix(target, "http://") ||
		strings.HasPrefix(target, "https://") ||
		strings.HasPrefix(target, "mailto:")
}

type agrInvocation struct {
	file string
	line int
	raw  string
}

func validateSkillAGRCommands(root *cobra.Command, skillDir string) (int, []error) {
	var docs []string
	err := filepath.WalkDir(skillDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".md") {
			docs = append(docs, path)
		}
		return nil
	})
	if err != nil {
		return 0, []error{fmt.Errorf("walk %s: %w", skillDir, err)}
	}
	slices.Sort(docs)

	var errs []error
	checked := 0
	for _, docPath := range docs {
		raw, err := os.ReadFile(docPath)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		rel, _ := filepath.Rel(skillDir, docPath)
		invocations := extractAGRInvocations(filepath.ToSlash(rel), string(raw))
		for _, inv := range invocations {
			checked++
			if err := validateAGRInvocation(root, inv.raw); err != nil {
				errs = append(errs, fmt.Errorf("%s:%d: %q: %w", inv.file, inv.line, inv.raw, err))
			}
		}
	}
	return checked, errs
}

func extractAGRInvocations(file, content string) []agrInvocation {
	var results []agrInvocation
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var fence markdownFence
	var contBuf strings.Builder
	contStartLine := 0

	collect := func(logical string, line int) {
		record := func(seg string) {
			if cmd, ok := trimToAGRInvocation(seg); ok {
				results = append(results, agrInvocation{file: file, line: line, raw: cmd})
			}
		}
		for _, seg := range splitShellSegments(logical) {
			record(seg)
			for _, sub := range extractCommandSubstitutions(seg) {
				record(sub)
			}
		}
	}

	flushFenceLine := func() {
		if contBuf.Len() == 0 {
			return
		}
		logical := strings.TrimSpace(contBuf.String())
		contBuf.Reset()
		if logical == "" || strings.HasPrefix(logical, "#") {
			return
		}
		collect(logical, contStartLine)
	}

	for idx, line := range lines {
		lineNum := idx + 1
		trimmed := strings.TrimSpace(line)
		if fence.toggle(trimmed) {
			flushFenceLine()
			continue
		}
		if fence.marker != "" {
			if !fence.shell {
				continue
			}
			if contBuf.Len() == 0 {
				contStartLine = lineNum
			}
			if before, continued := strings.CutSuffix(trimmed, "\\"); continued {
				contBuf.WriteString(strings.TrimSpace(before))
				contBuf.WriteByte(' ')
				continue
			}
			contBuf.WriteString(trimmed)
			flushFenceLine()
			continue
		}

		for _, span := range extractInlineCodeSpans(line) {
			collect(span, lineNum)
		}
	}
	flushFenceLine()
	return results
}

type markdownFence struct {
	marker string
	shell  bool
}

func (f *markdownFence) toggle(trimmed string) bool {
	if len(trimmed) < 3 {
		return false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return false
	}
	count := 0
	for count < len(trimmed) && trimmed[count] == ch {
		count++
	}
	if count < 3 {
		return false
	}
	info := trimmed[count:]
	if f.marker != "" {
		if !strings.HasPrefix(trimmed, f.marker) || info != "" {
			return false
		}
		*f = markdownFence{}
		return true
	}
	if strings.Contains(info, "`") {
		return false
	}
	f.marker = trimmed[:count]
	tags := strings.Fields(info)
	f.shell = len(tags) == 0 || slices.Contains([]string{"sh", "bash", "zsh", "shell", "console"}, strings.ToLower(tags[0]))
	return true
}

func extractInlineCodeSpans(line string) []string {
	var spans []string
	for i := 0; i < len(line); {
		if line[i] != '`' {
			i++
			continue
		}
		ticks := 0
		for i+ticks < len(line) && line[i+ticks] == '`' {
			ticks++
		}
		marker := strings.Repeat("`", ticks)
		end := strings.Index(line[i+ticks:], marker)
		if end < 0 {
			break
		}
		spans = append(spans, strings.TrimSpace(line[i+ticks:i+ticks+end]))
		i += ticks + end + ticks
	}
	return spans
}

func splitShellSegments(input string) []string {
	var segments []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	subDepth := 0
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			segments = append(segments, s)
		}
		cur.Reset()
	}
	runes := []rune(input)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\\' && !inSingle && i+1 < len(runes):
			cur.WriteRune(r)
			i++
			cur.WriteRune(runes[i])
		case r == '\'' && !inDouble:
			inSingle = !inSingle
			cur.WriteRune(r)
		case r == '"' && !inSingle:
			inDouble = !inDouble
			cur.WriteRune(r)
		// Keep pipelines inside $(...) intact until extractCommandSubstitutions.
		case inSingle || inDouble:
			cur.WriteRune(r)
		case r == '(' && (subDepth > 0 || i > 0 && runes[i-1] == '$'):
			subDepth++
			cur.WriteRune(r)
		case subDepth > 0:
			if r == ')' {
				subDepth--
			}
			cur.WriteRune(r)
		case r == ';' || r == '|' || r == '→':
			if r == '|' && i+1 < len(runes) && runes[i+1] == '|' {
				i++
			}
			flush()
		case r == '&' && i+1 < len(runes) && runes[i+1] == '&':
			i++
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return segments
}

func extractCommandSubstitutions(segment string) []string {
	var subs []string
	for i := 0; i < len(segment)-2; i++ {
		if segment[i] != '$' || segment[i+1] != '(' {
			continue
		}
		depth := 1
		inSingle := false
		inDouble := false
		j := i + 2
		for j < len(segment) && depth > 0 {
			c := segment[j]
			switch {
			case c == '\\' && !inSingle && j+1 < len(segment):
				j++
			case c == '\'' && !inDouble:
				inSingle = !inSingle
			case c == '"' && !inSingle:
				inDouble = !inDouble
			case !inSingle && !inDouble && c == '(':
				depth++
			case !inSingle && !inDouble && c == ')':
				depth--
			}
			j++
		}
		if depth == 0 {
			inner := strings.TrimSpace(segment[i+2 : j-1])
			subs = append(subs, splitShellSegments(inner)...)
			i = j - 1
		}
	}
	return subs
}

func trimToAGRInvocation(segment string) (string, bool) {
	s := strings.TrimSpace(segment)
	s = strings.TrimPrefix(s, "$ ")
	// Strip leading VAR=VALUE environment assignments (e.g. FOO=1 agr ...).
	for {
		tok, rest, hasRest := strings.Cut(s, " ")
		if !hasRest {
			break
		}
		if eq := strings.IndexByte(tok, '='); eq > 0 && isEnvVarName(tok[:eq]) {
			s = strings.TrimSpace(rest)
			continue
		}
		break
	}
	if !strings.HasPrefix(s, "agr ") && !strings.HasPrefix(s, "agr\t") {
		return "", false
	}
	return s, true
}

func isEnvVarName(name string) bool {
	for i, r := range name {
		if i == 0 && r >= '0' && r <= '9' {
			return false
		}
		isLetter := (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
		isDigit := r >= '0' && r <= '9'
		if !isLetter && !isDigit && r != '_' {
			return false
		}
	}
	return name != ""
}

func validateAGRInvocation(root *cobra.Command, raw string) error {
	tokens, err := splitShellTokens(raw)
	if err != nil {
		return err
	}
	if len(tokens) < 2 || tokens[0] != "agr" {
		return nil
	}

	args := tokens[1:]
	// Skip leading global persistent flags before the subcommand token.
	idx := 0
	for idx < len(args) {
		tok := args[idx]
		if tok == "--" {
			return fmt.Errorf("unexpected -- before subcommand")
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			break
		}
		if tok == "--help" || tok == "-h" || tok == "--version" || tok == "-v" {
			return nil
		}
		consumed, err := validateFlagToken(root, root, args, idx)
		if err != nil {
			return err
		}
		idx += consumed
	}
	if idx >= len(args) {
		return nil
	}

	// Placeholder command pattern such as `agr <command> --generate-skeleton`.
	if isPlaceholderToken(args[idx]) {
		return validateCommandArgs(root, root, args[idx+1:])
	}

	curr := root
	for idx < len(args) {
		tok := args[idx]
		if tok == "--" {
			break
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			break
		}
		if isPlaceholderToken(tok) {
			break
		}
		child, found := findPublicChild(curr, tok)
		if found {
			curr = child
			idx++
			continue
		}
		if curr == root {
			return fmt.Errorf("unknown agr command %q", tok)
		}
		if curr.HasAvailableSubCommands() {
			return fmt.Errorf("unknown subcommand %q under %q", tok, curr.CommandPath())
		}
		// Validate leaf arguments together, including those following flags.
		break
	}

	if curr == root {
		return fmt.Errorf("missing agr subcommand")
	}

	remaining := args[idx:]
	if curr.HasAvailableSubCommands() && !hasHelpFlag(remaining) {
		return fmt.Errorf("%q is a command group and requires a subcommand", curr.CommandPath())
	}

	return validateCommandArgs(root, curr, remaining)
}

func validateCommandArgs(root, cmd *cobra.Command, args []string) error {
	var target string
	for i := 0; i < len(args); {
		tok := args[i]
		if tok == "--" {
			if target == "" && i+1 < len(args) {
				target = args[i+1]
			}
			break
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" || isPlaceholderToken(tok) {
			if target == "" {
				target = tok
			}
			i++
			continue
		}
		consumed, err := validateFlagToken(root, cmd, args, i)
		if err != nil {
			return err
		}
		i += consumed
	}
	if cmd == root || target == "" || isPlaceholderToken(target) {
		return nil
	}
	// Usage may include [flags] or explicit flag values such as --name <name>.
	usage, _, _ := strings.Cut(cmd.Use, " --")
	if !strings.ContainsAny(strings.ReplaceAll(usage, "[flags]", ""), "<[") {
		return fmt.Errorf("unexpected subcommand or argument %q on %q", target, cmd.CommandPath())
	}
	switch cmd.CommandPath() {
	case "agr schema":
		if !hasPublicCommandID(root, target) {
			return fmt.Errorf("unknown schema target %q", target)
		}
	case "agr api call":
		if _, ok := apimeta.Get().Action(target); !ok {
			return fmt.Errorf("unknown API action %q", target)
		}
	case "agr explain":
		return validateExplainTarget(strings.TrimSpace(target))
	}
	return nil
}

func validateExplainTarget(code string) error {
	upper := strings.ToUpper(code)
	// Mirror the exit aliases and special cases in cli.explainCodeData.
	switch upper {
	case "EXIT-CODES", "0", "1", "2", "4", "255", "CLIENTERROR.NETWORKERROR":
		return nil
	}
	if clouderror.HasExact(code) || strings.HasPrefix(upper, "DATA_PLANE_") {
		return nil
	}
	codes, err := skillCLIExplainCodes()
	if err != nil {
		return err
	}
	if !codes[upper] {
		return fmt.Errorf("unknown explain target %q", code)
	}
	return nil
}

// The CLI registry is private. Read just its keys once, including explain-only codes.
var skillCLIExplainCodes = sync.OnceValues(func() (map[string]bool, error) {
	path := filepath.Join("..", "..", "internal", "cli", "error_codes.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("read CLI explain codes: %w", err)
	}
	for node := range ast.Preorder(file) {
		spec, ok := node.(*ast.ValueSpec)
		if !ok || len(spec.Names) != 1 || spec.Names[0].Name != "errorDefinitions" || len(spec.Values) != 1 {
			continue
		}
		registry, ok := spec.Values[0].(*ast.CompositeLit)
		if !ok {
			break
		}
		codes := make(map[string]bool, len(registry.Elts))
		for _, elem := range registry.Elts {
			entry, ok := elem.(*ast.KeyValueExpr)
			if !ok {
				return nil, fmt.Errorf("unexpected entry in CLI errorDefinitions")
			}
			key, ok := entry.Key.(*ast.BasicLit)
			if !ok || key.Kind != token.STRING {
				return nil, fmt.Errorf("expected string literal key in CLI errorDefinitions")
			}
			code, err := strconv.Unquote(key.Value)
			if err != nil {
				return nil, err
			}
			codes[code] = true
		}
		return codes, nil
	}
	return nil, fmt.Errorf("cannot find CLI errorDefinitions in %s", path)
})

func validateFlagToken(root, cmd *cobra.Command, args []string, idx int) (int, error) {
	tok := args[idx]
	if name, ok := strings.CutPrefix(tok, "--"); ok {
		flagName, _, hasEq := strings.Cut(name, "=")
		if isPlaceholderToken(flagName) {
			return 1, nil
		}
		flag := lookupLongFlag(root, cmd, flagName)
		if flag == nil {
			return 0, fmt.Errorf("unknown flag --%s on %q", flagName, cmd.CommandPath())
		}
		if !hasEq && flag.NoOptDefVal == "" {
			return consumeFlagValue(args, idx)
		}
		return 1, nil
	}

	shortCluster := tok[1:]
	for pos, r := range shortCluster {
		if r == '<' || r == '[' || r == '.' {
			return 1, nil
		}
		flag := lookupShortFlag(root, cmd, string(r))
		if flag == nil {
			return 0, fmt.Errorf("unknown flag -%c on %q", r, cmd.CommandPath())
		}
		if flag.NoOptDefVal == "" {
			// Value attached to same token or carried in the next token.
			if pos+1 < len(shortCluster) {
				return 1, nil
			}
			return consumeFlagValue(args, idx)
		}
	}
	return 1, nil
}

func consumeFlagValue(args []string, idx int) (int, error) {
	if idx+1 == len(args) {
		// Documentation can mention a flag on its own.
		return 1, nil
	}
	value := args[idx+1]
	if value != "-" && strings.HasPrefix(value, "-") {
		if n, err := strconv.ParseFloat(value, 64); err != nil || math.IsInf(n, 0) {
			return 0, fmt.Errorf("flag %s requires a value before %q", args[idx], value)
		}
	}
	return 2, nil
}

func lookupLongFlag(root, cmd *cobra.Command, name string) *pflag.Flag {
	if f := cmd.Flags().Lookup(name); f != nil && !f.Hidden {
		return f
	}
	if f := cmd.InheritedFlags().Lookup(name); f != nil && !f.Hidden {
		return f
	}
	if f := root.PersistentFlags().Lookup(name); f != nil && !f.Hidden {
		return f
	}
	return nil
}

func lookupShortFlag(root, cmd *cobra.Command, short string) *pflag.Flag {
	if f := cmd.Flags().ShorthandLookup(short); f != nil && !f.Hidden {
		return f
	}
	if f := cmd.InheritedFlags().ShorthandLookup(short); f != nil && !f.Hidden {
		return f
	}
	if f := root.PersistentFlags().ShorthandLookup(short); f != nil && !f.Hidden {
		return f
	}
	return nil
}

func findPublicChild(parent *cobra.Command, token string) (*cobra.Command, bool) {
	for _, child := range parent.Commands() {
		if child == nil || !child.IsAvailableCommand() || child.Hidden {
			continue
		}
		if child.Name() == token || slices.Contains(child.Aliases, token) {
			return child, true
		}
	}
	return nil, false
}

func hasPublicCommandID(root *cobra.Command, commandID string) bool {
	curr := root
	for part := range strings.SplitSeq(commandID, ".") {
		next, ok := findPublicChild(curr, part)
		if !ok {
			return false
		}
		curr = next
	}
	return curr != root
}

func hasHelpFlag(args []string) bool {
	for _, tok := range args {
		if tok == "--" {
			return false
		}
		if tok == "--help" || tok == "-h" {
			return true
		}
	}
	return false
}

func isPlaceholderToken(tok string) bool {
	return tok == "..." ||
		strings.ContainsAny(tok, "<>[]") ||
		strings.HasPrefix(tok, "...") ||
		strings.HasSuffix(tok, "...")
}

func splitShellTokens(input string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	inSingle := false
	inDouble := false

	for i := 0; i < len(input); i++ {
		c := input[i]
		switch {
		case c == '\\' && !inSingle && i+1 < len(input):
			i++
			cur.WriteByte(input[i])
			inToken = true
		case c == '\'' && !inDouble:
			inSingle = !inSingle
			inToken = true
		case c == '"' && !inSingle:
			inDouble = !inDouble
			inToken = true
		case !inSingle && !inDouble && (c == ' ' || c == '\t'):
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if inSingle || inDouble {
		return nil, fmt.Errorf("unterminated quote in %q", input)
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

func joinErrors(errs []error) string {
	parts := make([]string, len(errs))
	for i, err := range errs {
		parts[i] = err.Error()
	}
	return strings.Join(parts, "; ")
}
