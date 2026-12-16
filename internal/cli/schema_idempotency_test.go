package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// TestRequestAcceptsClientToken pins the derivation that keeps reported
// idempotency tied to the request contract instead of a hand-edited list.
func TestRequestAcceptsClientToken(t *testing.T) {
	if cli.RequestAcceptsClientTokenForTest(nil) {
		t.Fatal("nil request schema must not claim client-token support")
	}
	flag := "volume-name"
	request := &cli.RequestSchema{Type: "object", Properties: map[string]cli.PropertySchema{
		"VolumeName": {Type: "string", CliFlag: &flag},
	}}
	if cli.RequestAcceptsClientTokenForTest(request) {
		t.Fatal("request without ClientToken must not claim client-token support")
	}
	tokenFlag := "client-token"
	request.Properties["ClientToken"] = cli.PropertySchema{Type: "string", CliFlag: &tokenFlag}
	if !cli.RequestAcceptsClientTokenForTest(request) {
		t.Fatal("ClientToken request member not recognised")
	}
}

// TestIdempotencyFollowsDeclaredDescriptor covers the three idempotency states
// against production descriptors, so the derivation cannot drift from the real
// commands: a ClientToken request derives client_token, a command without one
// stays at none, and an explicit declaration wins over derivation.
func TestIdempotencyFollowsDeclaredDescriptor(t *testing.T) {
	forkDescriptor := registeredDef(t, "tool.fork")
	if forkDescriptor.Spec.Idempotency != "" {
		t.Fatalf("tool.fork must derive idempotency from its request contract, spec declares %q", forkDescriptor.Spec.Idempotency)
	}

	t.Run("client token request derives client_token", func(t *testing.T) {
		registerTestSchemas(t, forkDescriptor)
		requireIdempotency(t, "tool.fork", "client_token")
		requireClientTokenHint(t, "tool.fork", true, true)
		requireClientTokenHint(t, "tool.fork", false, false)
	})

	t.Run("request without client token stays none", func(t *testing.T) {
		registerTestSchemas(t, withoutClientToken(forkDescriptor), registeredDef(t, "tool.get"))
		requireIdempotency(t, "tool.fork", "none")
		requireIdempotency(t, "tool.get", "none")
		requireClientTokenHint(t, "tool.fork", true, false)
	})

	t.Run("explicit idempotency wins over derivation", func(t *testing.T) {
		// tool.create is a mapped API command whose request carries ClientToken,
		// so it only stays at none when the declaration overrides derivation.
		mapped := registeredDef(t, "tool.create")
		registerTestSchemas(t, mapped)
		requireIdempotency(t, "tool.create", "client_token")

		explicit := forkDescriptor
		explicit.Spec.Idempotency = "none"
		mapped.Spec.Idempotency = "none"
		registerTestSchemas(t, explicit, mapped)
		requireIdempotency(t, "tool.fork", "none")
		requireIdempotency(t, "tool.create", "none")
		requireClientTokenHint(t, "tool.fork", true, false)
		requireClientTokenHint(t, "tool.create", true, false)
	})
}

func registerTestSchemas(t *testing.T, descriptors ...command.Def) {
	t.Helper()
	restore := cli.RegisterRegistrySchemaDefsForTest(descriptors)
	t.Cleanup(restore)
}

func requireIdempotency(t *testing.T, commandID, want string) {
	t.Helper()
	for _, schema := range cli.GetAllSchemasForTest() {
		if schema.Name == commandID {
			if schema.Idempotency != want {
				t.Fatalf("%s idempotency = %q, want %q", commandID, schema.Idempotency, want)
			}
			return
		}
	}
	t.Fatalf("schema for %q not found", commandID)
}

func requireClientTokenHint(t *testing.T, commandID string, retryable, want bool) {
	t.Helper()
	failure := &output.Failure{Code: "INTERNAL_ERROR", Retryable: retryable, Hint: "Try again."}
	hint := cli.WithIdempotencyHintForTest(commandID, failure).Hint
	if got := strings.Contains(hint, "--client-token"); got != want {
		t.Fatalf("%s retryable=%t client-token hint = %t, want %t (hint=%q)", commandID, retryable, got, want, hint)
	}
}

// withoutClientToken strips the ClientToken contract from a production
// descriptor, which is the shape of a command that cannot dedupe retries.
func withoutClientToken(desc command.Def) command.Def {
	desc.Spec.Flags = slices.DeleteFunc(slices.Clone(desc.Spec.Flags), func(flag command.FlagSpec) bool {
		return flag.Name == "client-token"
	})
	if desc.API == nil {
		panic("descriptor has no API metadata")
	}
	api := *desc.API
	api.Fields = slices.DeleteFunc(slices.Clone(api.Fields), func(field apicli.FieldSpec) bool {
		return field.Name == "ClientToken"
	})
	desc.API = &api
	return desc
}

func registeredDef(t *testing.T, id string) command.Def {
	t.Helper()
	registry, err := commands.Registry()
	if err != nil {
		t.Fatal(err)
	}
	def, ok := registry.Lookup(id)
	if !ok {
		t.Fatalf("missing command %s", id)
	}
	return def
}
