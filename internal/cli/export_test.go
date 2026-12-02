package cli

import (
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// Test-only seams. Schema idempotency and explain-code coverage have to be
// checked against production descriptors, and those live in command packages
// that import this one, so those tests live in the external cli_test package
// and read the helpers here.
var (
	CanonicalCommandIDForTest        = canonicalCommandID
	CommandSupportsJSONForTest       = commandSupportsJSON
	GetAllSchemasForTest             = getAllSchemas
	IsNDJSONAllowedCommandForTest    = isNDJSONAllowedCommand
	RequestAcceptsClientTokenForTest = requestAcceptsClientToken
	WithIdempotencyHintForTest       = withIdempotencyHint
)

// RegisterRegistrySchemaDescriptorsForTest replaces the registered command
// descriptors for a test and returns a restore function for t.Cleanup.
func RegisterRegistrySchemaDescriptorsForTest(descriptors []command.Descriptor) func() {
	prevOrder := append([]string(nil), registrySchemaSeedOrder...)
	prevSeeds := make(map[string]CommandSchema, len(registrySchemaSeedsByID))
	for id, schema := range registrySchemaSeedsByID {
		prevSeeds[id] = cloneCommandSchema(schema)
	}
	prevAPI := make(map[string]apicli.APIDescriptor, len(registryAPIDescriptors))
	for id, api := range registryAPIDescriptors {
		prevAPI[id] = api
	}
	registerRegistrySchemaDescriptors(descriptors)
	return func() {
		registrySchemaSeedOrder = prevOrder
		registrySchemaSeedsByID = prevSeeds
		registryAPIDescriptors = prevAPI
	}
}

// ExplainCodeForTest looks up explain metadata for a failure code.
func ExplainCodeForTest(code string) (meaning, kind string, exitCode int) {
	explained, _ := explainCodeData(normalizeExplainCode(code))
	return explained.Meaning, explained.Kind, explained.ExitCode
}
