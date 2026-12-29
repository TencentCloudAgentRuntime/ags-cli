// Package policy controls command discovery and selection for MCP.
package policy

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

type Tier uint8

const (
	AlwaysDenied Tier = iota
	AllowedDefault
	OptInOnly
)

var reviewed = map[string]Tier{
	"instance.code.run":      AllowedDefault,
	"instance.create":        AllowedDefault,
	"instance.delete":        AllowedDefault,
	"instance.exec":          AllowedDefault,
	"instance.file.download": AllowedDefault,
	"instance.file.upload":   AllowedDefault,
	"instance.get":           AllowedDefault,
	"instance.list":          AllowedDefault,
	"tool.get":               AllowedDefault,
	"tool.list":              AllowedDefault,

	"api.call":                            AlwaysDenied,
	"apikey.create":                       AlwaysDenied,
	"credential.oauth2.acquire":           AlwaysDenied,
	"credential.oauth2.complete":          AlwaysDenied,
	"credential.provider.create":          AlwaysDenied,
	"credential.provider.delete":          AlwaysDenied,
	"credential.provider.update":          AlwaysDenied,
	"credential.secret.delete":            AlwaysDenied,
	"credential.secret.get":               AlwaysDenied,
	"credential.secret.list":              AlwaysDenied,
	"credential.secret.set":               AlwaysDenied,
	"harness.create":                      AlwaysDenied,
	"harness.endpoint":                    AlwaysDenied,
	"harness.prompt":                      AlwaysDenied,
	"harness.update":                      AlwaysDenied,
	"harness.web":                         AlwaysDenied,
	"identity.token.create":               AlwaysDenied,
	"instance.browser.vnc":                AlwaysDenied,
	"instance.mobile.connect":             AlwaysDenied,
	"model-provider.create":               AlwaysDenied,
	"model-provider.update":               AlwaysDenied,
	"registry.skill-package.download-url": AlwaysDenied,
	"registry.skill-package.upload-url":   AlwaysDenied,

	// DescribeCredentialProviderList returns open JSON without an api.json response schema.
	"credential.provider.get":  AlwaysDenied,
	"credential.provider.list": AlwaysDenied,

	// Private records can carry plaintext isSecret values in Version.Descriptors
	// and unredacted Version.SourceConfig, including in mutation responses.
	"registry.record.create":       AlwaysDenied,
	"registry.record.update":       AlwaysDenied,
	"registry.record.get":          AlwaysDenied,
	"registry.record.version.list": AlwaysDenied,
	"registry.record.sync":         AlwaysDenied,
	"registry.record.cancel":       AlwaysDenied,
	"registry.record.approve":      AlwaysDenied,
	"registry.record.reject":       AlwaysDenied,
	// Preview fetches an outbound HTTP URL and returns the untrusted remote Body.
	"registry.record.preview": AlwaysDenied,

	// Two-step workflow logs cleanup failures to stderr and uses string-typed JSON flags.
	"instance.debug": AlwaysDenied,

	// Full harness configurations can include plaintext MCP header values.
	"harness.get":              AlwaysDenied,
	"harness.list":             AlwaysDenied,
	"harness.revision.create":  AlwaysDenied,
	"harness.revision.get":     AlwaysDenied,
	"harness.revision.list":    AlwaysDenied,
	"harness.revision.publish": AlwaysDenied,

	"apikey.delete":               OptInOnly,
	"apikey.list":                 OptInOnly,
	"deployment.create":           OptInOnly,
	"identity.create":             OptInOnly,
	"identity.delete":             OptInOnly,
	"identity.get":                OptInOnly,
	"identity.list":               OptInOnly,
	"identity.update":             OptInOnly,
	"pre-cache-image-task.create": OptInOnly,
	"tool.create":                 OptInOnly,
	"tool.fork":                   OptInOnly,
	"volume-template.create":      OptInOnly,
	"volume.create":               OptInOnly,

	// Handwritten workflows without api.json schemas. MCP header values are redacted or absent.
	"harness.status":        OptInOnly,
	"harness.revision.diff": OptInOnly,
	"harness.tool.get":      OptInOnly,
	"harness.tool.list":     OptInOnly,

	// Provider metadata contains credential references and TokenHub key IDs only.
	"model-provider.get":           OptInOnly,
	"model-provider.list":          OptInOnly,
	"model-provider.revision.get":  OptInOnly,
	"model-provider.revision.list": OptInOnly,

	// List responses report the configured storage role ARN.
	"volume.list":          OptInOnly,
	"volume-template.list": OptInOnly,
}

func ExplicitlyReviewed(id string) bool {
	_, ok := reviewed[id]
	return ok
}

func ExplicitIDs() []string { return slices.Sorted(maps.Keys(reviewed)) }

// Conditional effects require review of the specific projected inputs, even
// when the command itself was already approved.
var reviewedConditionalEffects = map[string][]string{
	"instance.exec":     {"create:instance", "delete:instance"},
	"instance.code.run": {"create:instance", "delete:instance"},
}

func Classify(d command.Def) Tier {
	s := d.Spec
	if d.Source == command.SourceBuiltin || s.Hidden || !s.SupportsJSON || s.LocalOnly {
		return AlwaysDenied
	}
	if tier, ok := reviewed[s.ID]; ok {
		for _, effect := range s.Output.ConditionalEffects {
			if !slices.Contains(reviewedConditionalEffects[s.ID], effect) {
				return AlwaysDenied
			}
		}
		return tier
	}
	if len(s.Output.ConditionalEffects) == 0 && command.ValidateEffects(s.Output.Effects) {
		return OptInOnly
	}
	return AlwaysDenied
}

func ReadOnly(d command.Def) bool {
	out := d.Spec.Output
	if d.Spec.LocalMutation || Classify(d) == AlwaysDenied || !command.ValidateEffects(out.Effects) {
		return false
	}
	for _, effects := range [][]string{out.Effects, out.ConditionalEffects} {
		for _, effect := range effects {
			if kind, _, _ := command.ParseEffect(effect); kind != "read" {
				return false
			}
		}
	}
	return true
}

func Delete(d command.Def) bool {
	for _, e := range d.Spec.Output.Effects {
		if kind, _, _ := command.ParseEffect(e); kind == "delete" {
			return true
		}
	}
	return strings.HasSuffix(d.Spec.ID, ".delete")
}

// Searchable lists canonical commands eligible for --include in this registry.
func Searchable(reg *command.Registry, readOnly bool) []command.Def {
	var out []command.Def
	for d := range reg.All() {
		if Classify(d) != AlwaysDenied && (!readOnly || ReadOnly(d)) {
			out = append(out, d)
		}
	}
	return out
}

func Select(reg *command.Registry, include []string, readOnly bool) ([]command.Def, error) {
	var out []command.Def
	if len(include) == 0 {
		for d := range reg.All() {
			if Classify(d) == AllowedDefault && (!readOnly || ReadOnly(d)) {
				out = append(out, d)
			}
		}
		return out, nil
	}
	seen := map[string]bool{}
	for _, id := range include {
		d, ok := reg.Lookup(id)
		if !ok || d.Spec.ID != id || Classify(d) == AlwaysDenied {
			return nil, fmt.Errorf("unknown or disabled --include command %q", id)
		}
		if readOnly && !ReadOnly(d) {
			return nil, fmt.Errorf("--include %q conflicts with --read-only", id)
		}
		if !seen[id] {
			out = append(out, d)
			seen[id] = true
		}
	}
	return out, nil
}
