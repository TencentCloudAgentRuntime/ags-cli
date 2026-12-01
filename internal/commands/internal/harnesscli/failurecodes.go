//go:build preview

package harnesscli

import "slices"

// FailureCodes groups the failure codes this shared package can emit by the
// helper area that produces them. Wrappers declare only the areas they reach,
// so a schema never claims a failure the command cannot trigger.

// SpecFailureCodes are the codes the spec shortcuts emit on create and update.
func SpecFailureCodes() []string {
	return []string{"INVALID_MCP", "MISSING_MODEL", "MISSING_REQUIRED_FLAG"}
}

// SpecCreateFailureCodes are the codes only the create path reaches: the
// initialization merge validates the role and VPC inputs that cannot change
// later, and an empty session space is rejected on create only.
func SpecCreateFailureCodes() []string {
	return []string{
		"INVALID_JSON_FLAG", "INVALID_NETWORK_MODE", "INVALID_SESSION_SPACE",
		"NETWORK_CONFLICT", "ROLE_ARN_CONFLICT",
	}
}

// SpecUpdateFailureCodes are the codes only the update path reaches.
func SpecUpdateFailureCodes() []string { return []string{"NOTHING_TO_UPDATE"} }

// ModelRefFailureCodes are the codes the --model, --default-model, --skill and
// --plugin shortcuts report for a malformed or inconsistent reference.
func ModelRefFailureCodes() []string {
	return []string{
		"DEFAULT_MODEL_NOT_SELECTED", "DUPLICATE_MODEL_REFERENCE",
		"INVALID_MODEL_REFERENCE", "INVALID_REGISTRY_REFERENCE",
	}
}

// TagFailureCodes are the codes --tags reports; harness and model-provider both
// expose the flag.
func TagFailureCodes() []string { return []string{"DUPLICATE_TAG", "INVALID_TAG"} }

// FileInputFailureCodes are the codes the @file reader reports (TextFlag).
func FileInputFailureCodes() []string { return []string{"INVALID_FILE_INPUT"} }

// StdinFailureCodes are the codes the single-stdin guard reports (SingleStdin).
func StdinFailureCodes() []string { return []string{"STDIN_CONFLICT"} }

// ModelInputFailureCodes are the codes the model-provider --model and --models
// shortcuts report (RegisteredModels and JSONFlag).
func ModelInputFailureCodes() []string {
	return []string{"DUPLICATE_MODEL", "INVALID_JSON_FLAG", "INVALID_MODEL"}
}

// RequestFlagFailureCodes are the codes a shortcut flag mixed with --request
// reports (RejectWithRequest).
func RequestFlagFailureCodes() []string { return []string{"REQUEST_FLAG_CONFLICT"} }

func MCPFailureCodes() []string {
	return []string{
		"DUPLICATE_MCP_NAME", "FLAG_CONFLICT", "INVALID_MCP", "INVALID_MCP_CREDENTIAL",
		"INVALID_MCP_HEADER", "INVALID_MCP_NAME", "MISSING_REQUIRED_FLAG", "UNKNOWN_MCP_NAME",
		"UNUSED_MCP_CREDENTIAL",
	}
}

func ListFailureCodes() []string {
	return []string{"DUPLICATE_FILTER", "FLAG_CONFLICT", "INVALID_FILTER", "INVALID_PAGINATION", "INVALID_TAG"}
}

// ProviderFailureCodes are the codes both model-provider paths reach through
// the source and credential shortcuts.
func ProviderFailureCodes() []string {
	return []string{"FLAG_CONFLICT", "MISSING_REQUIRED_FLAG"}
}

// ProviderUpdateFailureCodes is the code only the update path reaches: a
// modify call with no field to change. Create always supplies a source.
func ProviderUpdateFailureCodes() []string {
	return []string{"NOTHING_TO_UPDATE"}
}

// DeploymentFailureCodes are the codes resolving a Harness Deployment reaches
// before any token is acquired: a Harness that was never published has no
// Deployment to address.
func DeploymentFailureCodes() []string {
	return []string{"HARNESS_NOT_DEPLOYED"}
}

func EndpointFailureCodes() []string {
	return []string{"EMPTY_DEPLOYMENT_TOKEN", "HARNESS_NOT_DEPLOYED"}
}

func MarketFailureCodes() []string {
	return []string{"INVALID_TOOL_TYPE"}
}

func RevisionFailureCodes() []string {
	return []string{"INVALID_REVISION"}
}

// AllFailureCodes is the union of every code emitted anywhere in this package.
func AllFailureCodes() []string {
	return MergeFailureCodes(
		SpecFailureCodes(), SpecCreateFailureCodes(), SpecUpdateFailureCodes(),
		ModelRefFailureCodes(), TagFailureCodes(), FileInputFailureCodes(),
		StdinFailureCodes(), ModelInputFailureCodes(), RequestFlagFailureCodes(),
		MCPFailureCodes(), ListFailureCodes(), ProviderFailureCodes(),
		ProviderUpdateFailureCodes(),
		EndpointFailureCodes(), DeploymentFailureCodes(), MarketFailureCodes(), RevisionFailureCodes(),
	)
}

// MergeFailureCodes concatenates ordered code lists and keeps the first
// occurrence of each code, so a wrapper can compose helper areas that overlap
// (for example SpecFailureCodes and MCPFailureCodes both declare
// MISSING_REQUIRED_FLAG) without publishing a duplicate entry.
func MergeFailureCodes(groups ...[]string) []string {
	var out []string
	for _, group := range groups {
		for _, code := range group {
			if !slices.Contains(out, code) {
				out = append(out, code)
			}
		}
	}
	return out
}
