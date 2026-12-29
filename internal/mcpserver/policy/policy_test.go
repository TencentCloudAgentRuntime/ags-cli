package policy

import (
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

func TestReadOnly(t *testing.T) {
	for _, tc := range []struct {
		id      string
		local   bool
		effects []string
		want    bool
	}{
		{"instance.list", false, nil, false},
		{"instance.get", false, nil, false},
		{"tool.list", false, nil, false},
		{"tool.get", false, nil, false},
		{"instance.create", false, nil, false},
		{"instance.list", true, nil, false},
		{"instance.list", true, []string{"read:instance"}, false},
		{"instance.list", false, []string{"read:"}, false},
		{"instance.list", false, []string{"read:instance", "update:instance"}, false},
		{"instance.list", false, []string{"read:instance", "read:tool"}, true},
		{"api.call", false, []string{"read:instance"}, false},
	} {
		d := command.Def{Spec: command.Spec{ID: tc.id, SupportsJSON: true, LocalMutation: tc.local}}
		d.Spec.Output.Effects = tc.effects
		if got := ReadOnly(d); got != tc.want {
			t.Errorf("%s local=%t effects=%v: got %t", tc.id, tc.local, tc.effects, got)
		}
	}
}

func TestConditionalEffectReview(t *testing.T) {
	for _, tc := range []struct {
		id          string
		conditional []string
		want        Tier
	}{
		{"new.command", []string{"delete:x"}, AlwaysDenied},
		{"identity.update", []string{"delete:x"}, AlwaysDenied},
		{"instance.list", []string{"read:tool"}, AlwaysDenied},
		{"instance.exec", []string{"create:instance", "delete:instance"}, AllowedDefault},
		{"instance.code.run", []string{"delete:instance"}, AllowedDefault},
		{"instance.exec", []string{"create:instance", "delete:x"}, AlwaysDenied},
		{"instance.code.run", []string{"delete:x"}, AlwaysDenied},
	} {
		d := command.Def{Spec: command.Spec{ID: tc.id, SupportsJSON: true,
			Output: command.OutputSpec{Effects: []string{"read:instance"}, ConditionalEffects: tc.conditional},
		}}
		if got := Classify(d); got != tc.want || ReadOnly(d) {
			t.Errorf("%s %q: tier=%v want %v, readOnly=%t", tc.id, tc.conditional, got, tc.want, ReadOnly(d))
		}
	}
}

func TestClassify(t *testing.T) {
	d := command.Def{Spec: command.Spec{ID: "new.command", SupportsJSON: true}}
	for _, effects := range [][]string{nil, {""}, {"read:"}, {"read: "}, {"read"}, {"write:tool"}, {"read:tool", "bad"}} {
		d.Spec.Output.Effects = effects
		if command.ValidateEffects(effects) || Classify(d) != AlwaysDenied {
			t.Errorf("accepted %q", effects)
		}
	}
	d.Spec.Output.Effects = []string{"read:tool", "create:tool", "update:tool", "delete:tool"}
	if Classify(d) != OptInOnly {
		t.Error("valid effects must allow opt-in")
	}
	for _, id := range []string{
		"api.call", "apikey.create", "identity.token.create", "credential.oauth2.acquire", "credential.oauth2.complete",
		"credential.secret.get", "credential.secret.set", "credential.secret.delete", "credential.secret.list",
		"credential.provider.create", "credential.provider.update", "credential.provider.delete",
		"credential.provider.get", "credential.provider.list",
		"registry.record.approve", "registry.record.reject", "registry.record.get", "registry.record.version.list",
		"registry.record.sync", "registry.record.cancel", "registry.record.preview",
		"instance.browser.vnc", "instance.mobile.connect", "harness.endpoint", "harness.web", "harness.prompt", "harness.create", "harness.update",
		"harness.get", "harness.list", "harness.revision.create", "harness.revision.get", "harness.revision.list", "harness.revision.publish",
		"model-provider.create", "model-provider.update", "registry.skill-package.download-url", "registry.skill-package.upload-url", "registry.record.create", "registry.record.update",
	} {
		d.Spec.ID = id
		if Classify(d) != AlwaysDenied {
			t.Errorf("allowed %s", id)
		}
	}
	for _, id := range []string{"instance.list", "tool.fork", "new.command"} {
		d.Spec.ID = id
		for _, block := range []func(*command.Def){
			func(d *command.Def) { d.Source = command.SourceBuiltin },
			func(d *command.Def) { d.Spec.Hidden = true },
			func(d *command.Def) { d.Spec.SupportsJSON = false },
			func(d *command.Def) { d.Spec.LocalOnly = true },
		} {
			blocked := d
			block(&blocked)
			if Classify(blocked) != AlwaysDenied {
				t.Errorf("structural denial bypassed by %s", id)
			}
		}
	}
}

func TestReadOnlyWithReviewedConditionalRead(t *testing.T) {
	const id = "instance.list"
	reviewedConditionalEffects[id] = []string{"read:tool"}
	t.Cleanup(func() { delete(reviewedConditionalEffects, id) })
	d := command.Def{Spec: command.Spec{ID: id, SupportsJSON: true,
		Output: command.OutputSpec{Effects: []string{"read:instance"}, ConditionalEffects: []string{"read:tool"}},
	}}
	if !ReadOnly(d) {
		t.Error("a reviewed conditional read does not mutate state")
	}
}
