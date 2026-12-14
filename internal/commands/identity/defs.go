package identity

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/command"

// Defs returns the identity commands.
func Defs() []command.Def {
	return []command.Def{
		createDef(),
		deleteDef(),
		getDef(),
		listDef(),
		tokenCreateDef(),
		updateDef(),
	}
}

func identityGroups() []command.GroupSpec {
	return []command.GroupSpec{{Path: []string{"identity"}, Use: "identity", Short: "Manage workload identities"}}
}

func tokenGroups() []command.GroupSpec {
	return append(identityGroups(), command.GroupSpec{Path: []string{"identity", "token"}, Use: "token", Short: "Manage workload access tokens"})
}
