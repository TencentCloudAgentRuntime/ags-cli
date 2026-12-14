package cli

import (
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

// RegisterRegistrySchemaDefsForTest replaces the registered command
// descriptors for a test and returns a restore function for t.Cleanup.
func RegisterRegistrySchemaDefsForTest(descriptors []command.Def) func() {
	prevOrder := append([]string(nil), registrySchemaSeedOrder...)
	prevSeeds := make(map[string]CommandSchema, len(registrySchemaSeedsByID))
	for id, schema := range registrySchemaSeedsByID {
		prevSeeds[id] = cloneCommandSchema(schema)
	}
	prevAPI := make(map[string]command.APIBinding, len(registryBindings))
	for id, api := range registryBindings {
		prevAPI[id] = api
	}
	registerRegistrySchemaDefs(descriptors)
	return func() {
		registrySchemaSeedOrder = prevOrder
		registrySchemaSeedsByID = prevSeeds
		registryBindings = prevAPI
		invalidateSchemaCatalog()
	}
}

// ExplainResultForTest uses the same normalization and rendering as agr explain.
func ExplainResultForTest(code string) *CmdResult {
	result, _ := explainFn(explainCmd, []string{code})
	return result
}
