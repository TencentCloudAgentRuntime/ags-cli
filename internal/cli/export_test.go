package cli

import (
	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdschema"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// Test-only access to schema derivation and explain for external CLI tests.
var (
	CanonicalCommandIDForTest        = canonicalCommandID
	ChannelIndependentForTest        = channelIndependent
	CommandSupportsJSONForTest       = commandSupportsJSON
	GetAllSchemasForTest             = getAllSchemas
	IsNDJSONAllowedCommandForTest    = isNDJSONAllowedCommand
	RequestAcceptsClientTokenForTest = cmdschema.AcceptsClientToken
	WithIdempotencyHintForTest       = withIdempotencyHint
)

// RegisterRegistrySchemaDefsForTest replaces the registered command
// descriptors for a test and returns a restore function for t.Cleanup.
func RegisterRegistrySchemaDefsForTest(descriptors []command.Def) func() {
	prev := commandRegistry
	commandRegistry = command.NewRegistry()
	for _, def := range descriptors {
		if def.Build == nil {
			def.Build = func(command.Deps) (command.Runtime, error) { panic("schema only") }
		}
		commandRegistry.MustRegister(def)
	}
	invalidateSchemaCatalog()
	return func() { commandRegistry = prev; invalidateSchemaCatalog() }
}

func buildCLIRegistryCommand(def command.Def, _ command.Deps) (*cobra.Command, error) {
	cmd := &cobra.Command{Use: def.Spec.Use}
	return cmd, configureRegistryCommand(cmd, def)
}

func getAllSchemas() []CommandSchema {
	var out []CommandSchema
	for def := range commandRegistry.All() {
		if !def.Spec.Hidden {
			out = append(out, finalizeSchema(schemaFromDef(def)))
		}
	}
	for _, def := range builtinSchemaDefs {
		out = append(out, finalizeSchema(schemaFromDef(def)))
	}
	return out
}

// ExplainResultForTest uses the same normalization and rendering as agr explain.
func ExplainResultForTest(code string) *CmdResult {
	result, _ := explainFn(explainCmd, []string{code})
	return result
}
