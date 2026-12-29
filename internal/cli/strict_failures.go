package cli

import (
	"fmt"
	"slices"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// EnableStrictFailureCodeCheck installs a process-wide assertion before tests
// start. No flag or environment variable enables it in the shipped CLI.
func EnableStrictFailureCodeCheck() {
	output.FailureCheckForTest = func(commandID string, f *output.Failure) {
		code := failure.Code(f.Code)
		def, registered := failure.LookupEmittable(code)
		if !registered {
			panic(fmt.Sprintf("%s emitted unregistered failure %q", commandID, code))
		}
		if def.Scope == failure.AllCommands {
			return
		}
		// A declared handler code (e.g. config.set) must not mask a leaked
		// startup error on a channel-independent command.
		if f.IsPreflight() {
			if validPreflight(commandID, f) {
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
			if code == failure.InvalidUsage || code == failure.InvalidJQExpression || (commandID == "agr" && code == failure.NDJSONRequiresStream) {
				return
			}
		} else if slices.Contains(schema.Failures, f.Code) {
			return
		}
		panic(fmt.Sprintf("%s emitted undeclared failure %s", commandID, code))
	}
}

func validPreflight(commandID string, f *output.Failure) bool {
	switch failure.Code(f.Code) {
	case failure.InvalidJQExpression:
		return commandID != serveSpec.ID && f.IsPreflightFrom(jqPreflightErr)
	case failure.JQRequiresJSON:
		return jqExpr != "" && !hasExplicitJSONOutput(rootCmd)
	case failure.SkeletonUnsupported:
		return generateSkeleton && !supportsSkeleton(commandID)
	case failure.ConfigInitFailed:
		return f.IsPreflightFrom(configInitErr)
	case failure.InvalidConfig:
		return f.IsPreflightFrom(configBasicsErr) || f.IsPreflightFrom(configCommandErr) ||
			(f.IsPreflightFrom(previewEnvErr) && !channelIndependent(commandID))
	default:
		return false
	}
}
