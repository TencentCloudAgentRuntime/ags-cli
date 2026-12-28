package cli

import (
	"fmt"
	"slices"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// EnableStrictFailureCodeCheck installs a process-wide assertion before tests
// start. No flag or environment variable enables it in the shipped CLI.
func EnableStrictFailureCodeCheck() {
	output.FailureCheckForTest = func(commandID string, failure *output.Failure) {
		code := failure.Code
		def, registered := errorDefinitions[code]
		if !registered || def.ExplainOnly {
			panic(fmt.Sprintf("%s emitted unregistered failure %q", commandID, code))
		}
		if def.Scope == allCommands {
			return
		}
		// A declared handler code (e.g. config.set) must not mask a leaked
		// startup error on a channel-independent command.
		if failure.IsPreflight() {
			if validPreflight(commandID, failure) {
				return
			}
			panic(fmt.Sprintf("%s emitted undeclared failure %s during preflight", commandID, code))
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

func validPreflight(commandID string, failure *output.Failure) bool {
	switch failure.Code {
	case "INVALID_JQ_EXPRESSION":
		if jqExpr == "" || !hasExplicitJSONOutput(rootCmd) {
			return false
		}
		_, err := output.CompileJQ(jqExpr)
		return err != nil
	case "JQ_REQUIRES_JSON":
		return jqExpr != "" && !hasExplicitJSONOutput(rootCmd)
	case "SKELETON_UNSUPPORTED":
		return generateSkeleton && !supportsSkeleton(commandID)
	case "CONFIG_INIT_FAILED":
		return failure.IsPreflightFrom(configInitErr)
	case "INVALID_CONFIG":
		return failure.IsPreflightFrom(configBasicsErr) || failure.IsPreflightFrom(configCommandErr) ||
			(failure.IsPreflightFrom(previewEnvErr) && !channelIndependent(commandID))
	default:
		return false
	}
}
