package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli/parsers"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	apimetapatch "github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch"
)

const (
	apiService = "ags"
	apiVersion = "v20250920"
)

func main() {
	apiDir := flag.String("api", filepath.Join("api", apiService, apiVersion), "directory containing api.json, api.patch.json, mapping.yaml and help.json")
	check := flag.Bool("check", false, "fail if generated files are stale")
	flag.Parse()
	args := flag.Args()
	if len(args) > 0 && args[0] == "check" {
		*check = true
	}
	if err := run(*apiDir, *check); err != nil {
		fmt.Fprintf(os.Stderr, "cobragen: %v\n", err)
		os.Exit(1)
	}
}

func run(apiDir string, check bool) error {
	stable, err := apimetapatch.LoadContract(apiDir, apimeta.Stable)
	if err != nil {
		return err
	}
	preview, err := apimetapatch.LoadContract(apiDir, apimeta.Preview)
	if err != nil {
		return err
	}
	if err := apimetapatch.ValidateCommandRetention(stable, preview); err != nil {
		return err
	}
	for _, contract := range []*apimetapatch.Contract{stable, preview} {
		if err := validate(contract.Spec, contract.Mapping); err != nil {
			return err
		}
	}
	files, err := renderTables(stable, preview)
	if err != nil {
		return err
	}
	obsolete, err := obsoleteOutputs(files)
	if err != nil {
		return err
	}
	if check {
		stale := append([]string(nil), obsolete...)
		for path, want := range files {
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, want) {
				stale = append(stale, path)
			}
		}
		sort.Strings(stale)
		if len(stale) > 0 {
			for _, path := range stale {
				fmt.Fprintf(os.Stderr, "stale: %s\n", path)
			}
			return fmt.Errorf("generated files are out of date; rerun go run ./cmd/internal/cobragen")
		}
		fmt.Println("cobragen outputs are up to date.")
		return nil
	}
	for _, path := range obsolete {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	for path, data := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
		fmt.Println("wrote", path)
	}
	return nil
}

func validate(spec *apimeta.Spec, mapping *apimeta.Mapping) error {
	var errs []string
	for _, issue := range mapping.Validate(spec) {
		if issue.IsError() {
			errs = append(errs, issue.String())
		}
	}
	for _, name := range mapping.MappedActionNames() {
		a := mapping.Actions[name]
		for field, fm := range a.Fields {
			if fm.Parser != "" && !parsers.Exists(fm.Parser) {
				errs = append(errs, fmt.Sprintf("[%s] %s field=%s: unknown parser %q", "UNKNOWN_PARSER", name, field, fm.Parser))
			}
		}
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return fmt.Errorf("validation failed:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

func positionalDescription(name string) string {
	switch name {
	case "instance-id":
		return "Sandbox instance ID."
	case "tool-id":
		return "Sandbox tool ID."
	case "key-id":
		return "API key ID."
	case "image-digest":
		return "Image digest."
	case "deployment-id":
		return "Deployment ID."
	case "harness-id":
		return "Harness ID, such as hns-a1b2c3d4."
	case "model-provider-id":
		return "Model provider ID, such as mp-a1b2c3d4."
	case "revision":
		return "Revision number."
	default:
		return strings.TrimSpace(exported(name) + ".")
	}
}

func groupSpecsForCommand(parts []string) []apimeta.GroupSpec {
	if len(parts) < 2 {
		return nil
	}
	var groups []apimeta.GroupSpec
	first := parts[0]
	groups = append(groups, apimeta.GroupSpec{
		Path:     []string{first},
		Use:      first,
		Short:    groupShort(first),
		Long:     groupLong(first),
		Aliases:  aliasesForGroup(first),
		Examples: groupExamples(first),
	})
	for i := 1; i < len(parts)-1; i++ {
		path := append([]string(nil), parts[:i+1]...)
		groups = append(groups, apimeta.GroupSpec{
			Path:     path,
			Use:      parts[i],
			Short:    subgroupShort(first, parts[i]),
			Long:     subgroupLong(first, parts[i]),
			Examples: groupExamples(strings.Join(path, ".")),
		})
	}
	return groups
}

func outputDescription(id, response string) string {
	switch id {
	case "apikey.create":
		return "API key create response."
	case "apikey.delete":
		return "API key delete response."
	case "apikey.list":
		return "API key list response."
	case "pre-cache-image-task.create":
		return "Image pre-cache task create response."
	case "pre-cache-image-task.get":
		return "Image pre-cache task response."
	case "pre-cache-image-cleanup-policy.create":
		return "Image pre-cache cleanup policy create response."
	case "pre-cache-image-cleanup-policy.delete":
		return "Image pre-cache cleanup policy delete response."
	case "pre-cache-image-cleanup-policy.list":
		return "Image pre-cache cleanup policy list response."
	case "pre-cache-image-cleanup-policy.update":
		return "Image pre-cache cleanup policy update response."
	case "instance.create":
		return "Instance create response."
	case "instance.delete":
		return "Instance stop response."
	case "instance.list":
		return "Instance list response."
	case "instance.pause":
		return "Instance pause response."
	case "instance.resume":
		return "Instance resume response."
	case "instance.update":
		return "Instance update response."
	case "tool.create":
		return "Sandbox tool create response."
	case "tool.delete":
		return "Sandbox tool delete response."
	case "tool.list":
		return "Sandbox tool list response."
	case "tool.update":
		return "Sandbox tool update response."
	case "deployment.create":
		return "Deployment create response."
	case "deployment.delete":
		return "Deployment delete response."
	case "deployment.get":
		return "Deployment details response."
	case "deployment.list":
		return "Deployment list response."
	case "deployment.update":
		return "Deployment update response."
	default:
		return response + " response."
	}
}

func outputEffects(id string) []string {
	switch id {
	case "gpu.group.list":
		return []string{"read:gpu-resource-group"}
	case "gpu.resource.list":
		return []string{"read:gpu-resource"}
	case "gpu.spec.list":
		return []string{"read:gpu-spec"}
	case "gpu.group.rename":
		return []string{"update:gpu-resource-group"}
	case "gpu.group.delete":
		return []string{"delete:gpu-resource-group"}
	case "pre-cache-image-cleanup-policy.create":
		return []string{"create:pre-cache-image-cleanup-policy"}
	case "pre-cache-image-cleanup-policy.delete":
		return []string{"delete:pre-cache-image-cleanup-policy"}
	case "pre-cache-image-cleanup-policy.list":
		return []string{"read:pre-cache-image-cleanup-policy"}
	case "pre-cache-image-cleanup-policy.update":
		return []string{"update:pre-cache-image-cleanup-policy"}
	case "instance.snapshot.create":
		return []string{"create:snapshot"}
	case "instance.snapshot.delete":
		return []string{"delete:snapshot"}
	case "instance.snapshot.list":
		return []string{"read:snapshot"}
	case "registry.create":
		return []string{"create:registry"}
	case "registry.update":
		return []string{"update:registry"}
	case "registry.delete":
		return []string{"delete:registry"}
	case "registry.record.create":
		return []string{"create:registry-record", "create:registry-record-version"}
	case "registry.record.update", "registry.record.sync":
		return []string{"update:registry-record", "create:registry-record-version"}
	case "registry.record.delete":
		return []string{"delete:registry-record"}
	case "registry.record.approve", "registry.record.reject", "registry.record.cancel":
		return []string{"update:registry-record-version"}
	case "registry.skill-package.upload-url":
		return []string{"update:registry-skill-package"}

	case "tool.create":
		return []string{"create:tool"}
	case "deployment.create":
		return []string{"create:deployment"}
	case "deployment.delete":
		return []string{"delete:deployment"}
	case "deployment.update":
		return []string{"update:deployment"}
	case "session.space.create":
		return []string{"create:session-space"}
	case "session.space.delete":
		return []string{"delete:session-space"}
	case "session.space.update":
		return []string{"update:session-space"}
	case "session.create":
		return []string{"create:session"}
	case "session.delete":
		return []string{"delete:session"}
	case "session.update":
		return []string{"update:session"}
	case "session.event.append":
		return []string{"create:event"}
	case "volume.create":
		return []string{"create:volume"}
	case "volume.delete":
		return []string{"delete:volume"}
	case "volume.update":
		return []string{"update:volume"}
	case "volume-template.create":
		return []string{"create:volume-template"}
	case "volume-template.delete":
		return []string{"delete:volume-template"}
	case "volume-template.update":
		return []string{"update:volume-template"}
	case "harness.create":
		return []string{"create:harness", "create:harness-revision", "update:harness-revision"}
	case "harness.update":
		return []string{"update:harness"}
	case "harness.delete":
		return []string{"delete:harness", "delete:deployment"}
	case "harness.revision.create":
		return []string{"create:harness-revision"}
	case "harness.revision.publish":
		return []string{"update:harness-revision"}
	case "model-provider.create":
		return []string{"create:model-provider", "create:model-provider-revision"}
	case "model-provider.update":
		return []string{"update:model-provider", "create:model-provider-revision"}
	case "model-provider.delete":
		return []string{"delete:model-provider"}

	case "apikey.list":
		return []string{"read:apikey"}
	case "deployment.get", "deployment.list":
		return []string{"read:deployment"}
	case "event.list":
		return []string{"read:event"}
	case "harness.engine.list":
		return []string{"read:harness-engine"}
	case "harness.get", "harness.list":
		return []string{"read:harness"}
	case "harness.revision.get", "harness.revision.list":
		return []string{"read:harness-revision"}
	case "instance.list", "instance.lookup":
		return []string{"read:instance"}
	case "model-provider.get", "model-provider.list":
		return []string{"read:model-provider"}
	case "model-provider.revision.get", "model-provider.revision.list":
		return []string{"read:model-provider-revision"}
	case "pre-cache-image-task.get", "pre-cache-image-task.list":
		return []string{"read:pre-cache-image-task"}
	case "registry.audit-log.list":
		return []string{"read:registry-audit-log"}
	case "registry.get", "registry.list":
		return []string{"read:registry"}
	case "registry.record.get", "registry.record.list", "registry.record.preview":
		return []string{"read:registry-record"}
	case "registry.record.version.list":
		return []string{"read:registry-record-version"}
	case "registry.skill-package.download-url":
		return []string{"read:registry-skill-package"}
	case "session.event.list":
		return []string{"read:event"}
	case "session.get", "session.list":
		return []string{"read:session"}
	case "session.space.get", "session.space.list":
		return []string{"read:session-space"}
	case "tool.list":
		return []string{"read:tool"}
	case "volume.list":
		return []string{"read:volume"}
	case "volume-template.list":
		return []string{"read:volume-template"}
	}
	return nil
}

func bindingFor(spec *apimeta.Spec, a *apimeta.ActionMapping, help *apimeta.Help) (apimeta.Binding, error) {
	id := a.Command
	h := help.Commands[id]
	cmd := apimeta.Binding{ID: id, Action: a.Name, Use: useForCommand(id), Aliases: aliasesForCommand(id), Short: h.Short, Long: h.Long,
		Examples: h.Examples, PreserveFlagOrder: h.PreserveFlagOrder}
	if cmd.Short == "" {
		cmd.Short = "Run " + id
	}
	cmd.Output = outputDescription(id, a.Response)
	cmd.Effects = outputEffects(id)
	for _, m := range spec.Object(a.Request).Members {
		if m.Disabled {
			continue
		}
		fm := a.Fields[m.Name]
		if fm != nil && fm.Excluded {
			cmd.Excluded = append(cmd.Excluded, m.Name)
			continue
		}
		f := apimeta.FieldSpec{Name: m.Name, Required: m.Required, AllowEmpty: fm != nil && fm.AllowEmpty, RequiredHint: h.Fields[m.Name].RequiredHint, Parser: parserForField(m, fm)}
		positional := fm != nil && fm.Positional
		if positional {
			name := apimeta.KebabCase(m.Name)
			cmd.Args = append(cmd.Args, apimeta.ArgSpec{Name: name, Description: positionalDescription(name), Required: !fm.OptionalPositional})
		}
		for _, in := range apimeta.FieldInputs(m, fm) {
			input := apimeta.InputSpec{Name: in.Flag, Shorthand: in.Shorthand, Aliases: in.Aliases, Positional: positional}
			if !positional {
				ih := help.Input(id, m, in.Flag)
				input.Flag = in.Flag
				input.Usage = ih.Usage
				if m.Required && !strings.Contains(strings.ToLower(ih.Usage), "required") {
					input.SchemaUsage = ih.Usage
					input.Usage = strings.TrimSpace(ih.Usage)
					if input.Usage == "" {
						input.Usage = in.Flag
					}
					input.Usage += " (required)"
				}
				input.Format, input.Fields, input.Examples, input.Values = ih.Format, ih.Fields, ih.Examples, ih.Values
				input.Type = apimeta.FlagType(cobraTypeForInput(in.Type))
				if in.Type == "enum" {
					input.SchemaType = "enum"
				}
				if in.Default != "" {
					var err error
					switch input.Type {
					case "int":
						input.Default, err = strconv.Atoi(in.Default)
					case "bool":
						input.Default, err = strconv.ParseBool(in.Default)
					default:
						input.Default = in.Default
					}
					if err != nil {
						return cmd, fmt.Errorf("%s --%s default: %w", id, in.Flag, err)
					}
				}
			}
			f.Inputs = append(f.Inputs, input)
		}
		cmd.Fields = append(cmd.Fields, f)
	}
	if len(cmd.Args) == 1 && (id == "instance.delete" || id == "tool.delete") {
		cmd.Args[0].Repeatable = true
	}
	return cmd, nil
}
