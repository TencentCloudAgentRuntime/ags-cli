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

func bindingFor(spec *apimeta.Spec, a *apimeta.ActionMapping, help *apimeta.Help) (apimeta.Binding, error) {
	id := a.Command
	h := help.Commands[id]
	cmd := apimeta.Binding{
		ID: id, Action: a.Name, Use: a.Use, Aliases: a.Aliases, Effects: a.Effects,
		Short: h.Short, Long: h.Long, Output: h.Output, Examples: h.Examples, PreserveFlagOrder: h.PreserveFlagOrder,
	}
	if cmd.Use == "" {
		cmd.Use = id[strings.LastIndexByte(id, '.')+1:]
	}
	if cmd.Short == "" {
		cmd.Short = "Run " + id
	}
	if cmd.Output == "" {
		cmd.Output = a.Response + " response."
	}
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
			description := help.Args[name]
			if description == "" {
				description = strings.TrimSpace(exported(name) + ".")
			}
			cmd.Args = append(cmd.Args, apimeta.ArgSpec{
				Name: name, Description: description, Required: !fm.OptionalPositional,
			})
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
	return cmd, nil
}
