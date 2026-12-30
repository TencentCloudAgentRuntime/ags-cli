package commands

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func TestRegistryIncludesAllKnownCommandModules(t *testing.T) {
	registry, err := Registry()
	if err != nil {
		t.Fatalf("Registry returned error: %v", err)
	}
	want := []string{
		"api.call",
		"apikey.create",
		"apikey.delete",
		"apikey.list",
		"deployment.create",
		"deployment.delete",
		"deployment.get",
		"deployment.list",
		"deployment.proxy",
		"deployment.update",
		"credential.oauth2.acquire",
		"credential.oauth2.complete",
		"credential.provider.create",
		"credential.provider.delete",
		"credential.provider.get",
		"credential.provider.list",
		"credential.provider.update",
		"credential.secret.delete",
		"credential.secret.get",
		"credential.secret.list",
		"credential.secret.set",
		"identity.create",
		"identity.delete",
		"identity.get",
		"identity.list",
		"identity.token.create",
		"identity.update",
		"pre-cache-image-task.create",
		"pre-cache-image-task.get",
		"instance.browser.vnc",
		"instance.code.run",
		"instance.create",
		"instance.debug",
		"instance.delete",
		"instance.exec",
		"instance.file.download",
		"instance.file.upload",
		"instance.get",
		"instance.list",
		"instance.login",
		"instance.mobile.adb",
		"instance.mobile.connect",
		"instance.mobile.disconnect",
		"instance.mobile.list",
		"instance.mobile.tunnel",
		"instance.pause",
		"instance.proxy",
		"instance.resume",
		"instance.update",
		"tool.create",
		"tool.delete",
		"tool.fork",
		"tool.get",
		"tool.list",
		"tool.update",
	}
	for _, id := range want {
		if _, ok := registry.Lookup(id); !ok {
			t.Fatalf("registry missing %s", id)
		}
	}
	// The known stable set must remain, while each channel may add commands.
	catalog := apimeta.Get()
	for id := range catalog.CommandIDs() {
		if _, ok := registry.Lookup(id); !ok {
			t.Fatalf("registry missing mapped %s", id)
		}
	}
}

type workflowEffect struct{ id, effect string }

func checkMappedEffects(binding apimeta.Binding, output command.OutputSpec, extras map[workflowEffect]string) error {
	for _, effect := range binding.Effects {
		if !slices.Contains(output.Effects, effect) {
			return fmt.Errorf("%s drops mapped effect %q", binding.ID, effect)
		}
	}
	seen := map[string]bool{}
	for _, effect := range output.Effects {
		if seen[effect] {
			return fmt.Errorf("%s repeats effect %q", binding.ID, effect)
		}
		seen[effect] = true
		if slices.Contains(binding.Effects, effect) {
			continue
		}
		key := workflowEffect{binding.ID, effect}
		if strings.TrimSpace(extras[key]) == "" {
			return fmt.Errorf("%s adds undocumented effect %q", binding.ID, effect)
		}
		delete(extras, key)
	}
	return nil
}

func TestRegistryPreservesMappedEffectsAndAliases(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		registry, err := Registry()
		if err != nil {
			t.Fatal(err)
		}
		extras := map[workflowEffect]string{}
		if apimeta.ActiveChannel() == apimeta.Preview {
			extras[workflowEffect{"harness.revision.create", "update:harness-revision"}] = "--publish publishes the newly created revision"
		}
		catalog := apimeta.Get()
		for def := range registry.All() {
			if binding, ok := catalog.Binding(def.Spec.ID); ok {
				if !slices.Equal(def.Spec.Aliases, binding.Aliases) {
					t.Errorf("%s aliases = %q, want mapped aliases %q", binding.ID, def.Spec.Aliases, binding.Aliases)
				}
				if err := checkMappedEffects(binding, def.Spec.Output, extras); err != nil {
					t.Error(err)
				}
			}
		}
		for key, reason := range extras {
			t.Errorf("stale workflow effect %s %q: %s", key.id, key.effect, reason)
		}
	})
}

func TestMappedEffectsRejectDrift(t *testing.T) {
	for _, tc := range []struct{ mapped, actual []string }{
		{[]string{"read:item", "delete:item"}, []string{"read:item"}},
		{[]string{"read:item"}, []string{"read:item", "delete:item"}},
		{[]string{"read:item"}, []string{"read:item", "read:item"}},
	} {
		binding := apimeta.Binding{ID: "item.get", Effects: tc.mapped}
		if err := checkMappedEffects(binding, command.OutputSpec{Effects: tc.actual}, nil); err == nil {
			t.Errorf("accepted mapped %v vs actual %v", tc.mapped, tc.actual)
		}
	}
}

func TestDeploymentExamplesCoverOperationalScenarios(t *testing.T) {
	registry, err := Registry()
	if err != nil {
		t.Fatalf("Registry returned error: %v", err)
	}
	wants := map[string][]string{
		"deployment.create": {
			"Example - Scale to zero after five idle minutes",
			"Example - Keep two instances active",
			`"Mode":"BEST_EFFORT"`,
			`"Mode":"STRICT"`,
			`"Mode":"EXCLUSIVE"`,
			"@scaling.json",
		},
		"deployment.delete": {
			"Example - Request deletion and return immediately",
			"Example - Wait until deletion completes or fails",
			"--wait",
		},
		"deployment.get": {
			"Example - Inspect the Deployment",
			"Example - Print the complete API response",
			".Data.Deployment.Status",
		},
		"deployment.list": {
			`"Name":"tool-id"`,
			`"Name":"deployment-name-like"`,
			"DELETE_FAILED",
			"(.Data.DeploymentSet // [])[].DeploymentId",
		},
		"deployment.update": {
			"Example - Increase active capacity",
			`"IdleAction":"PAUSE"`,
			`"IdleAction":"STOP"`,
			"Example - Clear all tags",
		},
		"deployment.proxy": {
			"Example - Forward the same local and remote port",
			"Example - Avoid a local port conflict",
			"--verbose",
		},
	}
	for id, required := range wants {
		module, ok := registry.Lookup(id)
		if !ok {
			t.Fatalf("registry missing %s", id)
		}
		examples := strings.Join(module.Spec.Examples, "\n")
		for _, want := range required {
			if !strings.Contains(examples, want) {
				t.Errorf("%s examples missing %q:\n%s", id, want, examples)
			}
		}
		seen := map[string]bool{}
		for _, example := range module.Spec.Examples {
			invocation := primaryAgrInvocation(example)
			if invocation == "" {
				t.Errorf("%s example has no agr invocation:\n%s", id, example)
				continue
			}
			if seen[invocation] {
				t.Errorf("%s repeats the same agr invocation in multiple examples:\n%s", id, invocation)
			}
			seen[invocation] = true
		}
	}
}

func TestDeploymentConfigurationHelpDocumentsFieldsAndDefaults(t *testing.T) {
	registry, err := Registry()
	if err != nil {
		t.Fatalf("Registry returned error: %v", err)
	}
	wants := map[string]map[string][]string{
		"deployment.create": {
			"scaling-configuration": {
				"MinInstanceCount",
				"MaxInstanceCount",
				"MaxInstanceRequestConcurrency",
				"default: 0",
				"default: 10",
				"default: 100",
			},
			"lifecycle-configuration": {
				"IdleTimeoutSeconds",
				"IdleAction",
				"default: 300",
				"default: STOP",
				"PAUSE",
			},
			"affinity-configuration": {
				"Mode",
				"HeaderName",
				"disabled by default",
				"BEST_EFFORT",
				"STRICT",
				"EXCLUSIVE",
				"X-Tencent-Agr-Affinity-Id",
			},
			"tags": {
				"Key",
				"Value",
				"no tags",
			},
		},
		"deployment.update": {
			"scaling-configuration": {
				"MinInstanceCount",
				"MaxInstanceCount",
				"MaxInstanceRequestConcurrency",
				"all three fields",
				"does not apply create defaults",
			},
			"lifecycle-configuration": {
				"IdleTimeoutSeconds",
				"IdleAction",
				"both fields",
				"does not apply create defaults",
			},
			"tags": {
				"Key",
				"Value",
				"replaces all tags",
				"[] clears all tags",
				"leave tags unchanged",
			},
		},
	}
	for commandID, flagWants := range wants {
		module, ok := registry.Lookup(commandID)
		if !ok {
			t.Fatalf("registry missing %s", commandID)
		}
		for flagName, required := range flagWants {
			flag, ok := findFlag(module.Spec.Flags, flagName)
			if !ok {
				t.Errorf("%s missing --%s", commandID, flagName)
				continue
			}
			help := strings.Join([]string{
				flag.Usage,
				flag.Format,
				strings.Join(flag.Fields, "\n"),
				strings.Join(flag.Values, "\n"),
			}, "\n")
			if len(flag.Fields) == 0 {
				t.Errorf("%s --%s must document object members under Fields", commandID, flagName)
			}
			if len(flag.Values) != 0 {
				t.Errorf("%s --%s must not flatten object members under Values: %v", commandID, flagName, flag.Values)
			}
			for _, want := range required {
				if !strings.Contains(help, want) {
					t.Errorf("%s --%s help missing %q:\n%s", commandID, flagName, want, help)
				}
			}
		}
	}

	module, ok := registry.Lookup("deployment.create")
	if !ok {
		t.Fatal("registry missing deployment.create")
	}
	affinity, ok := findFlag(module.Spec.Flags, "affinity-configuration")
	if !ok {
		t.Fatal("deployment.create missing --affinity-configuration")
	}
	if len(affinity.Fields) != 2 {
		t.Fatalf("affinity must have exactly two top-level fields, got %v", affinity.Fields)
	}
	if !strings.HasPrefix(affinity.Fields[0], "Mode:") || !strings.HasPrefix(affinity.Fields[1], "HeaderName:") {
		t.Fatalf("affinity fields must be Mode then HeaderName, got %v", affinity.Fields)
	}
	for _, mode := range []string{"BEST_EFFORT", "STRICT", "EXCLUSIVE"} {
		if !strings.Contains(affinity.Fields[0], mode) {
			t.Errorf("Mode field missing %s: %q", mode, affinity.Fields[0])
		}
		if strings.Contains(affinity.Fields[1], mode) {
			t.Errorf("HeaderName field unexpectedly contains %s: %q", mode, affinity.Fields[1])
		}
	}
}

func TestDeploymentConfigurationFlagsPreserveTaskOrder(t *testing.T) {
	registry, err := Registry()
	if err != nil {
		t.Fatalf("Registry returned error: %v", err)
	}
	wants := map[string][]string{
		"deployment.create": {
			"deployment-name", "tool-id", "scaling-configuration", "lifecycle-configuration",
			"affinity-configuration", "tags", "request",
		},
		"deployment.update": {
			"scaling-configuration", "lifecycle-configuration", "tags", "request",
		},
	}
	for commandID, want := range wants {
		module, ok := registry.Lookup(commandID)
		if !ok {
			t.Fatalf("registry missing %s", commandID)
		}
		if !module.Spec.PreserveFlagOrder {
			t.Errorf("%s must preserve declared flag order", commandID)
		}
		var got []string
		for _, flag := range module.Spec.Flags {
			got = append(got, flag.Name)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s flag order = %v, want %v", commandID, got, want)
		}
	}
}

func primaryAgrInvocation(example string) string {
	var commandLines []string
	for _, line := range strings.Split(example, "\n") {
		line = strings.TrimSpace(line)
		if len(commandLines) == 0 && !strings.Contains(line, "agr deployment ") {
			continue
		}
		commandLines = append(commandLines, line)
		if !strings.HasSuffix(line, `\`) {
			break
		}
	}
	return strings.Join(commandLines, " ")
}

func TestWaitFlagScope(t *testing.T) {
	registry, err := Registry()
	if err != nil {
		t.Fatalf("Registry returned error: %v", err)
	}
	wantWait := []string{
		"instance.create",
		"instance.delete",
		"instance.get",
		"instance.pause",
		"instance.resume",
		"instance.update",
		"tool.create",
		"tool.delete",
		"tool.fork",
		"tool.get",
		"tool.update",
	}
	for _, id := range wantWait {
		module, ok := registry.Lookup(id)
		if !ok {
			t.Fatalf("registry missing %s", id)
		}
		flag, ok := findFlag(module.Spec.Flags, "wait")
		if !ok || flag.Type != command.FlagBool || !flag.Workflow {
			t.Errorf("%s --wait = %#v, present = %v", id, flag, ok)
		}
		if module.API != nil {
			if flag, ok := findFlag(module.API.CommandSpec().Flags, "wait"); ok {
				t.Errorf("%s generated API snapshot unexpectedly includes workflow --wait: %#v", id, flag)
			}
		}
	}
	for _, id := range []string{"instance.list", "tool.list"} {
		module, _ := registry.Lookup(id)
		if flag, ok := findFlag(module.Spec.Flags, "wait"); ok {
			t.Errorf("%s unexpectedly exposes --wait: %#v", id, flag)
		}
	}
}

func findFlag(flags []command.FlagSpec, name string) (command.FlagSpec, bool) {
	for _, flag := range flags {
		if flag.Name == name {
			return flag, true
		}
	}
	return command.FlagSpec{}, false
}
