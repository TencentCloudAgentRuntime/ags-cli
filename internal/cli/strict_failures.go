package cli

import (
	"fmt"
	"slices"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// EnableStrictFailureCodeCheck installs a process-wide assertion before tests
// start. No flag or environment variable enables it in the shipped CLI.
func EnableStrictFailureCodeCheck() {
	output.FailureCheckForTest = func(commandID, code string) {
		def, registered := errorDefinitions[code]
		if !registered || def.ExplainOnly {
			panic(fmt.Sprintf("%s emitted unregistered failure %q", commandID, code))
		}
		// Classifier and global preflight failures can precede any handler.
		if def.Scope == allCommands || def.Framework {
			return
		}
		// Config failures can also come from a command handler. Exempt only
		// preflight errors present for this invocation.
		if (code == "CONFIG_INIT_FAILED" && configInitErr != nil) ||
			(code == "INVALID_CONFIG" && (configBasicsErr != nil || configCommandErr != nil)) {
			return
		}
		if commandID == "instance.mobile.tunnel" {
			commandID = "instance.mobile.connect"
		}
		schema, ok := buildSchemaCatalog(rootCmd).byName[commandID]
		if !ok {
			// Cobra can reject an unknown path before selecting a command.
			if code == "INVALID_USAGE" || code == "INVALID_JQ_EXPRESSION" || (commandID == "agr" && code == "NDJSON_REQUIRES_STREAM") {
				return
			}
		} else if slices.Contains(schema.Failures, code) {
			return
		}
		panic(fmt.Sprintf("%s emitted undeclared failure %s", commandID, code))
	}
}
