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
		if def.Scope == allCommands {
			return
		}
		// Exempt only the preflight failures active for this invocation.
		if (code == "JQ_REQUIRES_JSON" && jqExpr != "" && !hasExplicitJSONOutput(rootCmd)) ||
			(code == "SKELETON_UNSUPPORTED" && generateSkeleton && !supportsSkeleton(commandID)) ||
			(code == "CONFIG_INIT_FAILED" && configInitErr != nil) ||
			(code == "INVALID_CONFIG" && (configBasicsErr != nil || configCommandErr != nil || previewEnvErr != nil)) {
			return
		}
		if commandID == "instance.mobile.tunnel" {
			commandID = "instance.mobile.connect"
		}
		schema, ok := lookupSchema(rootCmd, commandID)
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
