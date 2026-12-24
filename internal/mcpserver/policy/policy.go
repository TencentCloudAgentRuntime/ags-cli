// Package policy is the server's closed set of reviewed capabilities.
package policy

import (
	"fmt"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

type Tier uint8

const (
	AlwaysDenied Tier = iota
	AllowedDefault
	OptInOnly
)

func Classify(d command.Def) Tier {
	s := d.Spec
	if d.Source == command.SourceBuiltin || s.Hidden || !s.SupportsJSON {
		return AlwaysDenied
	}
	switch s.ID {
	case "instance.get", "instance.list", "tool.get", "tool.list", "instance.create", "instance.delete", "instance.exec", "instance.code.run", "instance.file.upload", "instance.file.download":
		return AllowedDefault
	case "identity.token.create", "api.call", "credential.secret.get", "apikey.create", "instance.browser.vnc", "harness.endpoint":
		return AlwaysDenied
	case "tool.create", "tool.fork", "deployment.create", "instance.debug", "volume.create", "volume-template.create", "registry.record.approve", "registry.record.reject", "apikey.delete":
		return OptInOnly
	}
	if strings.HasPrefix(s.ID, "identity.") || strings.HasPrefix(s.ID, "credential.provider.") {
		return OptInOnly
	}
	return AlwaysDenied
}

// The four queries are explicitly audited overrides until their descriptors
// declare read effects. Empty effects never imply read access.
func ReadOnly(d command.Def) bool {
	if d.Spec.LocalMutation || Classify(d) == AlwaysDenied {
		return false
	}
	if len(d.Spec.Output.Effects) == 0 {
		switch d.Spec.ID {
		case "instance.get", "instance.list", "tool.get", "tool.list":
			return true
		}
		return false
	}
	for _, e := range d.Spec.Output.Effects {
		if !strings.HasPrefix(e, "read:") || e == "read:" {
			return false
		}
	}
	return true
}

func Delete(d command.Def) bool {
	for _, e := range d.Spec.Output.Effects {
		if strings.HasPrefix(e, "delete:") {
			return true
		}
	}
	return strings.HasSuffix(d.Spec.ID, ".delete")
}

// OptInOnly is reserved until the corresponding long-tail adapters are audited.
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
		if !ok || d.Spec.ID != id || Classify(d) != AllowedDefault {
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
