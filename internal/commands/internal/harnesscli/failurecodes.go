//go:build preview

package harnesscli

// FailureCodes groups the failure codes this shared package can emit by the
// helper area that produces them. Wrappers declare only the areas they reach,
// so a schema never claims a failure the command cannot trigger.
func SpecFailureCodes() []string {
	return []string{
		"INVALID_JSON_FLAG", "INVALID_MCP", "INVALID_NETWORK_MODE", "INVALID_SESSION_SPACE",
		"MISSING_MODEL", "MISSING_REQUIRED_FLAG", "NETWORK_CONFLICT", "NOTHING_TO_UPDATE",
		"ROLE_ARN_CONFLICT",
	}
}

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

func ProviderFailureCodes() []string {
	return []string{"FLAG_CONFLICT", "MISSING_REQUIRED_FLAG", "NOTHING_TO_UPDATE"}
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

func InputFailureCodes() []string {
	return []string{"DUPLICATE_MODEL", "INVALID_FILE_INPUT", "INVALID_JSON_FLAG", "INVALID_MODEL", "STDIN_CONFLICT"}
}

func FlagFailureCodes() []string {
	return []string{
		"DEFAULT_MODEL_NOT_SELECTED", "DUPLICATE_MODEL_REFERENCE", "DUPLICATE_TAG",
		"INVALID_MODEL_REFERENCE", "INVALID_REGISTRY_REFERENCE", "INVALID_TAG", "REQUEST_FLAG_CONFLICT",
	}
}

// AllFailureCodes is the union of every code emitted anywhere in this package.
func AllFailureCodes() []string {
	var out []string
	for _, codes := range [][]string{
		SpecFailureCodes(), MCPFailureCodes(), ListFailureCodes(), ProviderFailureCodes(),
		EndpointFailureCodes(), MarketFailureCodes(), RevisionFailureCodes(),
		InputFailureCodes(), FlagFailureCodes(),
	} {
		out = append(out, codes...)
	}
	return out
}
