package credential

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/command"

// Defs returns the credential commands.
func Defs() []command.Def {
	return []command.Def{
		oauth2AcquireDef(),
		oauth2CompleteDef(),
		providerCreateDef(),
		providerDeleteDef(),
		providerGetDef(),
		providerListDef(),
		providerUpdateDef(),
		secretDeleteDef(),
		secretGetDef(),
		secretListDef(),
		secretSetDef(),
	}
}

func providerGroups() []command.GroupSpec {
	return []command.GroupSpec{
		{Path: []string{"credential"}, Use: "credential", Short: "Manage credentials and providers"},
		{Path: []string{"credential", "provider"}, Use: "provider", Short: "Manage credential providers"},
	}
}

func secretGroups() []command.GroupSpec {
	return []command.GroupSpec{
		{Path: []string{"credential"}, Use: "credential", Short: "Manage credentials and providers"},
		{Path: []string{"credential", "secret"}, Use: "secret", Short: "Manage per-user managed secrets"},
	}
}

func oauth2Groups() []command.GroupSpec {
	return []command.GroupSpec{
		{Path: []string{"credential"}, Use: "credential", Short: "Manage credentials and providers"},
		{Path: []string{"credential", "oauth2"}, Use: "oauth2", Short: "OAuth2 authorization workflows"},
	}
}
