package apimeta

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

func TestWorkflowRequestContracts(t *testing.T) {
	spec := WorkflowSpec()
	payloads := map[string]string{
		"CreateWorkloadIdentity":             `{"Name":"agent","AllowedOAuth2ReturnUrls":["https://example.com/callback"],"Tags":[{"Key":"env","Value":"test"}]}`,
		"UpdateWorkloadIdentity":             `{"WorkloadIdentityId":"wi-1","Name":"agent","AllowedOAuth2ReturnUrls":["https://example.com/callback"],"Tags":[{"Key":"env","Value":"test"}]}`,
		"DeleteWorkloadIdentity":             `{"WorkloadIdentityId":"wi-1"}`,
		"DescribeWorkloadIdentityList":       `{"WorkloadIdentityIds":["wi-1"],"Limit":20,"Offset":0,"Filters":[{"Name":"tag-key","Values":["env"]}]}`,
		"CreateWorkloadAccessTokenForUserId": `{"WorkloadIdentityId":"wi-1","UserId":"user-1"}`,
		"CreateCredentialProvider":           `{"Name":"provider","Type":"OAuth2","Description":"test","Config":[{"Key":"client_id","Value":"client-1"}],"Tags":[{"Key":"env","Value":"test"}]}`,
		"UpdateCredentialProvider":           `{"ProviderId":"agc-1","Name":"provider","Description":"test","Config":[{"Key":"client_id","Value":"client-2"}],"Tags":[{"Key":"env","Value":"test"}],"Status":"ACTIVE"}`,
		"DeleteCredentialProvider":           `{"ProviderId":"agc-1"}`,
		"DescribeCredentialProviderList":     `{"ProviderIds":["agc-1"],"Limit":20,"Offset":0,"Filters":[{"Name":"type","Values":["OAuth2"]}]}`,
		"SetManagedSecret":                   `{"CredentialProviderId":"agc-1","UserId":"user-1","Secret":"example","Scope":"read:user","OverwriteAllowed":true,"Metadata":[{"Name":"env","Value":"test"}]}`,
		"GetManagedSecret":                   `{"CredentialProviderId":"agc-1","WorkloadIdentityToken":"token","Scope":"read:user"}`,
		"DeleteManagedSecret":                `{"CredentialProviderId":"agc-1","UserId":"user-1","Scope":"read:user"}`,
		"DescribeManagedSecretList":          `{"CredentialProviderId":"agc-1","Limit":20,"Offset":0,"UserIds":["user-1"],"Filters":[{"Name":"scope","Values":["read:user"]}]}`,
		"AcquireOAuth2AccessToken":           `{"WorkloadIdentityToken":"token","CredentialProviderId":"agc-1","OAuth2Flow":"AUTHORIZATION_CODE","Scopes":["read:user"],"OAuth2ReturnUrl":"https://example.com/callback","CustomState":"state","CustomParameters":[{"Key":"prompt","Value":"consent"}],"ForceAuthentication":true,"SessionUri":"urn:example:session"}`,
		"CompleteOAuth2AccessTokenAuth":      `{"SessionUri":"urn:example:session","UserId":"user-1"}`,
	}
	for action := range spec.Actions {
		if _, ok := payloads[action]; !ok {
			t.Errorf("no request fixture for %s", action)
		}
	}
	for action, raw := range payloads {
		t.Run(action, func(t *testing.T) {
			var payload map[string]any
			if err := json.Unmarshal([]byte(raw), &payload); err != nil {
				t.Fatal(err)
			}
			if err := spec.ValidateRequest(action, payload); err != nil {
				t.Fatalf("valid request: %v", err)
			}
			response := spec.Object(spec.Actions[action].Output)
			if response == nil || response.Type != "object" || len(response.Members) != 0 {
				t.Fatalf("response should remain an open object, got %+v", response)
			}

			unknown := maps.Clone(payload)
			unknown["Unexpected"] = "value"
			assertWorkflowUnknownField(t, spec.ValidateRequest(action, unknown), action+".Unexpected")

			for _, field := range []string{"Tags", "Filters", "Metadata", "CustomParameters", "Config"} {
				items, ok := payload[field].([]any)
				if !ok {
					continue
				}
				nested := maps.Clone(items[0].(map[string]any))
				nested["Unexpected"] = "value"
				unknown := maps.Clone(payload)
				unknown[field] = []any{nested}
				assertWorkflowUnknownField(t, spec.ValidateRequest(action, unknown), action+"."+field+"[0].Unexpected")
			}
		})
	}
}

func assertWorkflowUnknownField(t *testing.T, err error, path string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), path+": unknown field") {
		t.Errorf("expected unknown field error for %s, got %v", path, err)
	}
}

func TestWorkflowActionsAreDisjointFromOfficialActions(t *testing.T) {
	catalog, err := Get()
	if err != nil {
		t.Fatal(err)
	}
	for action := range WorkflowSpec().Actions {
		if _, ok := catalog.Spec.Actions[action]; ok {
			t.Errorf("%s is now official; remove its workflow-only contract", action)
		}
	}
}
