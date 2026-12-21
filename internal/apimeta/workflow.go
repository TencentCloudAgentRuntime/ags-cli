package apimeta

// WorkflowSpec holds the pre-snapshot identity and credential request contracts.
// Responses remain open JSON objects. Official actions take precedence and must
// never overlap this list.
func WorkflowSpec() *Catalog { return &workflow }

var workflow = Catalog{
	actions: []*CatalogAction{
		{Action: "AcquireOAuth2AccessToken", Request: "AcquireOAuth2AccessTokenRequest", Response: "AcquireOAuth2AccessTokenResponse"},
		{Action: "CompleteOAuth2AccessTokenAuth", Request: "CompleteOAuth2AccessTokenAuthRequest", Response: "CompleteOAuth2AccessTokenAuthResponse"},
		{Action: "CreateCredentialProvider", Request: "CreateCredentialProviderRequest", Response: "CreateCredentialProviderResponse"},
		{Action: "CreateWorkloadAccessTokenForUserId", Request: "CreateWorkloadAccessTokenForUserIdRequest", Response: "CreateWorkloadAccessTokenForUserIdResponse"},
		{Action: "CreateWorkloadIdentity", Request: "CreateWorkloadIdentityRequest", Response: "CreateWorkloadIdentityResponse"},
		{Action: "DeleteCredentialProvider", Request: "DeleteCredentialProviderRequest", Response: "DeleteCredentialProviderResponse"},
		{Action: "DeleteManagedSecret", Request: "DeleteManagedSecretRequest", Response: "DeleteManagedSecretResponse"},
		{Action: "DeleteWorkloadIdentity", Request: "DeleteWorkloadIdentityRequest", Response: "DeleteWorkloadIdentityResponse"},
		{Action: "DescribeCredentialProviderList", Request: "DescribeCredentialProviderListRequest", Response: "DescribeCredentialProviderListResponse"},
		{Action: "DescribeManagedSecretList", Request: "DescribeManagedSecretListRequest", Response: "DescribeManagedSecretListResponse"},
		{Action: "DescribeWorkloadIdentityList", Request: "DescribeWorkloadIdentityListRequest", Response: "DescribeWorkloadIdentityListResponse"},
		{Action: "GetManagedSecret", Request: "GetManagedSecretRequest", Response: "GetManagedSecretResponse"},
		{Action: "SetManagedSecret", Request: "SetManagedSecretRequest", Response: "SetManagedSecretResponse"},
		{Action: "UpdateCredentialProvider", Request: "UpdateCredentialProviderRequest", Response: "UpdateCredentialProviderResponse"},
		{Action: "UpdateWorkloadIdentity", Request: "UpdateWorkloadIdentityRequest", Response: "UpdateWorkloadIdentityResponse"},
	}, objects: []*Object{
		{Name: "AcquireOAuth2AccessTokenRequest", Members: []Member{
			{Name: "WorkloadIdentityToken", Type: "string", Member: "string"},
			{Name: "CredentialProviderId", Type: "string", Member: "string"},
			{Name: "OAuth2Flow", Type: "string", Member: "string"},
			{Name: "Scopes", Type: "list", Member: "string"},
			{Name: "OAuth2ReturnUrl", Type: "string", Member: "string"},
			{Name: "CustomState", Type: "string", Member: "string"},
			{Name: "CustomParameters", Type: "list", Member: "WorkflowCustomParameter"},
			{Name: "ForceAuthentication", Type: "bool", Member: "bool"},
			{Name: "SessionUri", Type: "string", Member: "string"},
		}},
		{Name: "CompleteOAuth2AccessTokenAuthRequest", Members: []Member{
			{Name: "SessionUri", Type: "string", Member: "string"},
			{Name: "UserId", Type: "string", Member: "string"},
		}},
		{Name: "CreateCredentialProviderRequest", Members: []Member{
			{Name: "Name", Type: "string", Member: "string"},
			{Name: "Type", Type: "string", Member: "string"},
			{Name: "Description", Type: "string", Member: "string"},
			{Name: "Config", Type: "list", Member: "WorkflowCredentialProviderConfig"},
			{Name: "Tags", Type: "list", Member: "WorkflowTag"},
		}},
		{Name: "CreateWorkloadAccessTokenForUserIdRequest", Members: []Member{
			{Name: "WorkloadIdentityId", Type: "string", Member: "string"},
			{Name: "UserId", Type: "string", Member: "string"},
		}},
		{Name: "CreateWorkloadIdentityRequest", Members: []Member{
			{Name: "Name", Type: "string", Member: "string"},
			{Name: "AllowedOAuth2ReturnUrls", Type: "list", Member: "string"},
			{Name: "Tags", Type: "list", Member: "WorkflowTag"},
		}},
		{Name: "DeleteCredentialProviderRequest", Members: []Member{
			{Name: "ProviderId", Type: "string", Member: "string"},
		}},
		{Name: "DeleteManagedSecretRequest", Members: []Member{
			{Name: "CredentialProviderId", Type: "string", Member: "string"},
			{Name: "UserId", Type: "string", Member: "string"},
			{Name: "Scope", Type: "string", Member: "string"},
		}},
		{Name: "DeleteWorkloadIdentityRequest", Members: []Member{
			{Name: "WorkloadIdentityId", Type: "string", Member: "string"},
		}},
		{Name: "DescribeCredentialProviderListRequest", Members: []Member{
			{Name: "ProviderIds", Type: "list", Member: "string"},
			{Name: "Limit", Type: "int", Member: "int"},
			{Name: "Offset", Type: "int", Member: "int"},
			{Name: "Filters", Type: "list", Member: "WorkflowFilter"},
		}},
		{Name: "DescribeManagedSecretListRequest", Members: []Member{
			{Name: "CredentialProviderId", Type: "string", Member: "string"},
			{Name: "Limit", Type: "int", Member: "int"},
			{Name: "Offset", Type: "int", Member: "int"},
			{Name: "UserIds", Type: "list", Member: "string"},
			{Name: "Filters", Type: "list", Member: "WorkflowFilter"},
		}},
		{Name: "DescribeWorkloadIdentityListRequest", Members: []Member{
			{Name: "WorkloadIdentityIds", Type: "list", Member: "string"},
			{Name: "Limit", Type: "int", Member: "int"},
			{Name: "Offset", Type: "int", Member: "int"},
			{Name: "Filters", Type: "list", Member: "WorkflowFilter"},
		}},
		{Name: "GetManagedSecretRequest", Members: []Member{
			{Name: "CredentialProviderId", Type: "string", Member: "string"},
			{Name: "WorkloadIdentityToken", Type: "string", Member: "string"},
			{Name: "Scope", Type: "string", Member: "string"},
		}},
		{Name: "SetManagedSecretRequest", Members: []Member{
			{Name: "CredentialProviderId", Type: "string", Member: "string"},
			{Name: "UserId", Type: "string", Member: "string"},
			{Name: "Secret", Type: "string", Member: "string"},
			{Name: "Scope", Type: "string", Member: "string"},
			{Name: "OverwriteAllowed", Type: "bool", Member: "bool"},
			{Name: "Metadata", Type: "list", Member: "WorkflowManagedSecretMetadata"},
		}},
		{Name: "UpdateCredentialProviderRequest", Members: []Member{
			{Name: "ProviderId", Type: "string", Member: "string"},
			{Name: "Name", Type: "string", Member: "string"},
			{Name: "Description", Type: "string", Member: "string"},
			{Name: "Config", Type: "list", Member: "WorkflowCredentialProviderConfig"},
			{Name: "Tags", Type: "list", Member: "WorkflowTag"},
			{Name: "Status", Type: "string", Member: "string"},
		}},
		{Name: "UpdateWorkloadIdentityRequest", Members: []Member{
			{Name: "WorkloadIdentityId", Type: "string", Member: "string"},
			{Name: "Name", Type: "string", Member: "string"},
			{Name: "AllowedOAuth2ReturnUrls", Type: "list", Member: "string"},
			{Name: "Tags", Type: "list", Member: "WorkflowTag"},
		}},
		{Name: "WorkflowCredentialProviderConfig", Members: []Member{
			{Name: "Key", Type: "string", Member: "string"},
			{Name: "Value", Type: "string", Member: "string"},
		}},
		{Name: "WorkflowCustomParameter", Members: []Member{
			{Name: "Key", Type: "string", Member: "string"},
			{Name: "Value", Type: "string", Member: "string"},
		}},
		{Name: "WorkflowFilter", Members: []Member{
			{Name: "Name", Type: "string", Member: "string"},
			{Name: "Values", Type: "list", Member: "string"},
		}},
		{Name: "WorkflowManagedSecretMetadata", Members: []Member{
			{Name: "Name", Type: "string", Member: "string"},
			{Name: "Value", Type: "string", Member: "string"},
		}},
		{Name: "WorkflowTag", Members: []Member{
			{Name: "Key", Type: "string", Member: "string"},
			{Name: "Value", Type: "string", Member: "string"},
		}},
	}}
