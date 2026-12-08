package credential_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

var (
	buildOnce sync.Once
	binPath   string
	buildErr  error
)

func ensureBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		out, err := exec.Command("go", "env", "GOMOD").Output()
		if err != nil {
			buildErr = fmt.Errorf("go env GOMOD: %w", err)
			return
		}
		repoRoot := filepath.Dir(strings.TrimSpace(string(out)))
		dir, err := os.MkdirTemp("", "agr-mock-integ-*")
		if err != nil {
			buildErr = err
			return
		}
		bin := filepath.Join(dir, "agr")
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		cmd := exec.Command("go", "build", "-buildvcs=false", "-o", bin, "./cmd/agr")
		cmd.Dir = repoRoot
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("build failed: %w\n%s", err, out)
			return
		}
		binPath = bin
	})
	if buildErr != nil {
		t.Fatalf("build: %v", buildErr)
	}
	return binPath
}

type runResult struct {
	stdout   string
	stderr   string
	exitCode int
}

func runAGR(t *testing.T, serverURL, stdin string, args ...string) runResult {
	t.Helper()
	bin := ensureBinary(t)
	home := t.TempDir()

	// serverURL is "https://127.0.0.1:PORT" — extract host:port for --cloud-endpoint.
	endpoint := strings.TrimPrefix(serverURL, "https://")
	endpoint = strings.TrimPrefix(endpoint, "http://")

	fullArgs := append([]string{
		"--cloud-endpoint", endpoint,
	}, args...)

	cmd := exec.CommandContext(t.Context(), bin, fullArgs...) // #nosec G204
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = []string{
		"HOME=" + home,
		"USERPROFILE=" + home,
		"PATH=" + os.Getenv("PATH"),
		"TENCENTCLOUD_SECRET_ID=test-sid",
		"TENCENTCLOUD_SECRET_KEY=test-skey",
		// Allow self-signed certs from httptest TLS server.
		"AGR_INSECURE_SKIP_VERIFY=1",
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run agr: %v", err)
		}
		exitCode = exitErr.ExitCode()
	}
	return runResult{stdout: stdout.String(), stderr: stderr.String(), exitCode: exitCode}
}

const contractVersion = "2025-09-20"

// This fixture describes the AGS wire contract independently of CLI validation.
var contractRequests = map[string]struct {
	required string
	optional string
}{
	"CreateWorkloadIdentity":             {"", "Name AllowedOAuth2ReturnUrls Tags"},
	"UpdateWorkloadIdentity":             {"WorkloadIdentityId", "Name AllowedOAuth2ReturnUrls Tags"},
	"DeleteWorkloadIdentity":             {"WorkloadIdentityId", ""},
	"DescribeWorkloadIdentityList":       {"", "WorkloadIdentityIds Offset Limit Filters"},
	"CreateWorkloadAccessTokenForUserId": {"WorkloadIdentityId UserId", ""},
	"SetManagedSecret":                   {"CredentialProviderId UserId Secret Scope", "OverwriteAllowed Metadata"},
	"GetManagedSecret":                   {"CredentialProviderId WorkloadIdentityToken Scope", ""},
	"DescribeManagedSecretList":          {"CredentialProviderId", "UserIds Offset Limit Filters"},
	"DeleteManagedSecret":                {"CredentialProviderId UserId", "Scope"},
	"AcquireOAuth2AccessToken":           {"WorkloadIdentityToken OAuth2Flow CredentialProviderId", "Scopes OAuth2ReturnUrl CustomState CustomParameters ForceAuthentication SessionUri"},
	"CompleteOAuth2AccessTokenAuth":      {"SessionUri UserId", ""},
	"CreateCredentialProvider":           {"Name Type", "Description Config Tags"},
	"UpdateCredentialProvider":           {"ProviderId", "Name Description Config Tags Status"},
	"DeleteCredentialProvider":           {"ProviderId", ""},
	"DescribeCredentialProviderList":     {"", "ProviderIds Offset Limit Filters"},
}

func validateContractRequest(r *http.Request) (string, map[string]any, error) {
	action := r.Header.Get("X-TC-Action")
	if r.Method != http.MethodPost {
		return action, nil, fmt.Errorf("expected POST, got %s", r.Method)
	}
	if version := r.Header.Get("X-TC-Version"); version != contractVersion {
		return action, nil, fmt.Errorf("expected X-TC-Version %s, got %q", contractVersion, version)
	}
	if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
		return action, nil, errors.New("missing Authorization header")
	}
	contract, ok := contractRequests[action]
	if !ok {
		return action, nil, fmt.Errorf("unexpected X-TC-Action %q", action)
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return action, nil, fmt.Errorf("read request body: %w", err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return action, nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	if body == nil {
		return action, nil, errors.New("request body must be a JSON object")
	}
	required := strings.Fields(contract.required)
	allowed := append(strings.Fields(contract.optional), required...)
	for key, value := range body {
		if !slices.Contains(allowed, key) {
			return action, nil, fmt.Errorf("unknown field %s", key)
		}
		if err := validateContractField(action, key, value); err != nil {
			return action, nil, fmt.Errorf("%s: %w", key, err)
		}
	}
	for _, key := range required {
		if _, ok := body[key]; !ok {
			return action, nil, fmt.Errorf("missing required field %s", key)
		}
	}
	return action, body, nil
}

func validateContractField(action, key string, value any) error {
	switch key {
	case "Tags", "Filters", "Metadata", "CustomParameters", "Config":
		return validateContractObjects(action, key, value)
	case "WorkloadIdentityIds", "ProviderIds", "UserIds", "AllowedOAuth2ReturnUrls", "Scopes":
		return validateContractStrings(value)
	case "Limit", "Offset":
		number, ok := value.(float64)
		if !ok || math.Trunc(number) != number {
			return errors.New("must be an integer")
		}
		if key == "Limit" && (number < 0 || number > 100) {
			return errors.New("must be between 0 and 100")
		}
		return nil
	case "OverwriteAllowed", "ForceAuthentication":
		if _, ok := value.(bool); !ok {
			return errors.New("must be a boolean")
		}
		return nil
	}
	s, ok := value.(string)
	if !ok {
		return errors.New("must be a string")
	}
	switch key {
	case "OAuth2Flow":
		if s != "AUTHORIZATION_CODE" {
			return errors.New("must be AUTHORIZATION_CODE")
		}
	case "Scope":
		if s == "" {
			return errors.New("must not be empty")
		}
		if action != "DeleteManagedSecret" && len(s) > 128 {
			return errors.New("must be at most 128 bytes")
		}
	case "Name":
		if (action == "CreateWorkloadIdentity" || action == "UpdateWorkloadIdentity") && utf8.RuneCountInString(s) > 128 {
			return errors.New("must be at most 128 characters")
		}
	case "UserId":
		if action == "SetManagedSecret" && len(s) > 128 {
			return errors.New("must be at most 128 bytes")
		}
	case "Secret":
		if len(s) > 65536 {
			return errors.New("must be at most 65536 bytes")
		}
	}
	return nil
}

func validateContractStrings(value any) error {
	items, ok := value.([]any)
	if !ok {
		return errors.New("must be an array of strings")
	}
	for _, item := range items {
		if _, ok := item.(string); !ok {
			return errors.New("must be an array of strings")
		}
	}
	return nil
}

func validateContractObjects(action, field string, value any) error {
	items, ok := value.([]any)
	if !ok {
		return errors.New("must be an array of objects")
	}
	if field == "Metadata" && len(items) > 20 {
		return errors.New("must have at most 20 items")
	}
	keys := [2]string{"Key", "Value"}
	switch field {
	case "Metadata":
		keys = [2]string{"Name", "Value"}
	case "Filters":
		keys = [2]string{"Name", "Values"}
	}
	for i, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("item %d must be an object", i)
		}
		if err := validateContractObject(action, field, keys, object); err != nil {
			return fmt.Errorf("item %d: %w", i, err)
		}
	}
	return nil
}

func validateContractObject(action, field string, keys [2]string, object map[string]any) error {
	for key := range object {
		if !slices.Contains(keys[:], key) {
			return fmt.Errorf("unknown field %s", key)
		}
	}
	for _, key := range keys {
		value, ok := object[key]
		if !ok {
			return fmt.Errorf("missing required field %s", key)
		}
		if key == "Values" {
			if err := validateContractStrings(value); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			continue
		}
		s, ok := value.(string)
		if !ok {
			return fmt.Errorf("%s must be a string", key)
		}
		if field == "Filters" && !contractFilterNameAllowed(action, s) {
			return fmt.Errorf("invalid filter name %q", s)
		}
		if field == "Metadata" && ((key == "Name" && len(s) > 64) || (key == "Value" && len(s) > 256)) {
			return fmt.Errorf("%s exceeds its byte limit", key)
		}
	}
	return nil
}

func contractFilterNameAllowed(action, name string) bool {
	tagName, hasTagPrefix := strings.CutPrefix(name, "tag:")
	tagFilter := name == "tag-key" || name == "tag-value" || (hasTagPrefix && tagName != "")
	switch action {
	case "DescribeWorkloadIdentityList":
		return tagFilter
	case "DescribeCredentialProviderList":
		return tagFilter || name == "type"
	case "DescribeManagedSecretList":
		return name == "scope"
	}
	return false
}

func strictContractServer(t *testing.T, wantAction, wantRequest, response string) *httptest.Server {
	t.Helper()
	wantBody := jsonObject(t, wantRequest)
	resp := jsonObject(t, response)
	resp["RequestId"] = "req-contract"
	var calls atomic.Int32
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		action, body, err := validateContractRequest(r)
		if err == nil && (action != wantAction || !reflect.DeepEqual(body, wantBody)) {
			err = fmt.Errorf("got %s %v, want %s %v", action, body, wantAction, wantBody)
		}
		reply := resp
		if err != nil {
			t.Errorf("unexpected AGS request for %s: %v", action, err)
			reply = map[string]any{
				"RequestId": "req-contract",
				"Error":     map[string]any{"Code": "InvalidParameter", "Message": err.Error()},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"Response": reply}); err != nil {
			t.Errorf("write AGS response: %v", err)
		}
	}))
	t.Cleanup(func() {
		ts.Close()
		if got := calls.Load(); got != 1 {
			t.Errorf("HTTP request count for %s = %d, want 1", wantAction, got)
		}
	})
	return ts
}

func jsonObject(t *testing.T, raw string) map[string]any {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal([]byte(raw), &result); err != nil || result == nil {
		t.Fatalf("expected a JSON object, got %q: %v", raw, err)
	}
	return result
}

func TestStrictContractValidator(t *testing.T) {
	for _, tc := range []struct {
		name, action, body, problem string
	}{
		{"valid optional fields", "CreateWorkloadIdentity", `{}`, ""},
		{"valid omitted scope", "DeleteManagedSecret", `{"CredentialProviderId":"agc-1","UserId":"user-1"}`, ""},
		{"valid tag filters", "DescribeWorkloadIdentityList", `{"Filters":[{"Name":"tag-key","Values":["env"]},{"Name":"tag-value","Values":["test"]},{"Name":"tag:env","Values":["test"]}]}`, ""},
		{"valid provider filter", "DescribeCredentialProviderList", `{"Filters":[{"Name":"type","Values":["OAuth2"]}]}`, ""},
		{"invalid JSON", "CreateWorkloadIdentity", `{"Name":`, "invalid JSON body"},
		{"trailing JSON", "CreateWorkloadIdentity", `{}{}`, "invalid JSON body"},
		{"null body", "CreateWorkloadIdentity", `null`, "must be a JSON object"},
		{"unknown action", "UnrecognizedAction", `{}`, "unexpected X-TC-Action"},
		{"unknown top-level field", "CreateWorkloadIdentity", `{"name":"agent"}`, "unknown field name"},
		{"required identity ID", "DeleteWorkloadIdentity", `{}`, "missing required field WorkloadIdentityId"},
		{"required set scope", "SetManagedSecret", `{"CredentialProviderId":"agc-1","UserId":"user-1","Secret":"example"}`, "missing required field Scope"},
		{"required get scope", "GetManagedSecret", `{"CredentialProviderId":"agc-1","WorkloadIdentityToken":"token"}`, "missing required field Scope"},
		{"required user ID", "CompleteOAuth2AccessTokenAuth", `{"SessionUri":"urn:example:session"}`, "missing required field UserId"},
		{"empty set scope", "SetManagedSecret", `{"CredentialProviderId":"agc-1","UserId":"user-1","Secret":"example","Scope":""}`, "Scope: must not be empty"},
		{"empty get scope", "GetManagedSecret", `{"CredentialProviderId":"agc-1","WorkloadIdentityToken":"token","Scope":""}`, "Scope: must not be empty"},
		{"empty delete scope", "DeleteManagedSecret", `{"CredentialProviderId":"agc-1","UserId":"user-1","Scope":""}`, "Scope: must not be empty"},
		{"null scope", "GetManagedSecret", `{"CredentialProviderId":"agc-1","WorkloadIdentityToken":"token","Scope":null}`, "Scope: must be a string"},
		{"unknown tag key", "CreateWorkloadIdentity", `{"Tags":[{"Key":"env","Value":"test","Extra":"value"}]}`, "Tags: item 0: unknown field Extra"},
		{"unknown filter key", "DescribeWorkloadIdentityList", `{"Filters":[{"Name":"tag-key","Values":["env"],"Value":"env"}]}`, "Filters: item 0: unknown field Value"},
		{"unknown metadata key", "SetManagedSecret", `{"CredentialProviderId":"agc-1","UserId":"user-1","Secret":"example","Scope":"read","Metadata":[{"Key":"env","Value":"test"}]}`, "Metadata: item 0: unknown field Key"},
		{"unknown parameter key", "AcquireOAuth2AccessToken", `{"CredentialProviderId":"agc-1","WorkloadIdentityToken":"token","OAuth2Flow":"AUTHORIZATION_CODE","CustomParameters":[{"Name":"prompt","Value":"consent"}]}`, "CustomParameters: item 0: unknown field Name"},
		{"unknown config key", "UpdateCredentialProvider", `{"ProviderId":"agc-1","Config":[{"Name":"client_id","Value":"example"}]}`, "Config: item 0: unknown field Name"},
		{"missing nested value", "CreateWorkloadIdentity", `{"Tags":[{"Key":"env"}]}`, "Tags: item 0: missing required field Value"},
		{"invalid nested type", "DescribeManagedSecretList", `{"CredentialProviderId":"agc-1","Filters":[{"Name":"scope","Values":"read"}]}`, "Values: must be an array of strings"},
		{"invalid identity filter", "DescribeWorkloadIdentityList", `{"Filters":[{"Name":"scope","Values":["read"]}]}`, "invalid filter name"},
		{"invalid secret filter", "DescribeManagedSecretList", `{"CredentialProviderId":"agc-1","Filters":[{"Name":"tag-key","Values":["env"]}]}`, "invalid filter name"},
		{"invalid provider filter", "DescribeCredentialProviderList", `{"Filters":[{"Name":"scope","Values":["read"]}]}`, "invalid filter name"},
		{"invalid flow", "AcquireOAuth2AccessToken", `{"CredentialProviderId":"agc-1","WorkloadIdentityToken":"token","OAuth2Flow":"CLIENT_CREDENTIALS"}`, "OAuth2Flow: must be AUTHORIZATION_CODE"},
		{"invalid limit", "DescribeWorkloadIdentityList", `{"Limit":101}`, "Limit: must be between 0 and 100"},
		{"invalid offset", "DescribeManagedSecretList", `{"CredentialProviderId":"agc-1","Offset":0.5}`, "Offset: must be an integer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			r.Header.Set("X-TC-Action", tc.action)
			r.Header.Set("X-TC-Version", contractVersion)
			r.Header.Set("Authorization", "signed")
			_, _, err := validateContractRequest(r)
			if tc.problem == "" {
				if err != nil {
					t.Fatalf("valid request failed: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.problem) {
				t.Fatalf("expected %q, got %v", tc.problem, err)
			}
		})
	}
}

func TestStrictContractValidatorHTTP(t *testing.T) {
	for _, tc := range []struct {
		method, version, authorization, problem string
	}{
		{http.MethodGet, contractVersion, "signed", "expected POST"},
		{http.MethodPost, "", "signed", "expected X-TC-Version"},
		{http.MethodPost, "2025-09-19", "signed", "expected X-TC-Version"},
		{http.MethodPost, contractVersion, "", "missing Authorization header"},
	} {
		r := httptest.NewRequest(tc.method, "/", strings.NewReader(`{}`))
		r.Header.Set("X-TC-Action", "CreateWorkloadIdentity")
		r.Header.Set("X-TC-Version", tc.version)
		r.Header.Set("Authorization", tc.authorization)
		if _, _, err := validateContractRequest(r); err == nil || !strings.Contains(err.Error(), tc.problem) {
			t.Errorf("expected %q, got %v", tc.problem, err)
		}
	}
}

func TestMockWorkflowContracts(t *testing.T) {
	const identities = `{"WorkloadIdentitySet":[{"WorkloadIdentityId":"wi-1","Name":"agent","AllowedOAuth2ReturnUrls":["https://example.com/callback"],"Tags":[{"Key":"env","Value":"test"}]}],"TotalCount":1}`
	const secret = `{"Secret":"super-secret-value-1234","Metadata":[{"Name":"env","Value":"test"}]}`
	const secretList = `{"ManagedSecretSet":[{"UserId":"user-1","MaskedSecret":"su****34","CreatedAt":"2026-01-01T00:00:00Z","Scope":"read:user","Metadata":[{"Name":"env","Value":"test"}]}],"TotalCount":1}`
	for _, tc := range []struct {
		name     string
		args     []string
		action   string
		request  string
		response string
		wantData string
	}{
		{
			name: "identity create", args: []string{"identity", "create", "--name", "agent", "--allowed-oauth2-return-urls", "https://example.com/callback", "--tags", "env=test"},
			action: "CreateWorkloadIdentity", request: `{"Name":"agent","AllowedOAuth2ReturnUrls":["https://example.com/callback"],"Tags":[{"Key":"env","Value":"test"}]}`,
			response: `{"WorkloadIdentityId":"wi-1"}`, wantData: `{"WorkloadIdentityId":"wi-1"}`,
		},
		{
			name: "identity update", args: []string{"identity", "update", "wi-1", "--name", "updated", "--tags", "env=test"},
			action: "UpdateWorkloadIdentity", request: `{"WorkloadIdentityId":"wi-1","Name":"updated","Tags":[{"Key":"env","Value":"test"}]}`,
			response: `{}`, wantData: `{"WorkloadIdentityId":"wi-1","Updated":true}`,
		},
		{
			name: "identity delete", args: []string{"identity", "delete", "wi-1"},
			action: "DeleteWorkloadIdentity", request: `{"WorkloadIdentityId":"wi-1"}`,
			response: `{}`, wantData: `{"WorkloadIdentityId":"wi-1","Deleted":true}`,
		},
		{
			name: "identity list", args: []string{"identity", "list", "--identity-ids", "wi-1", "--filter", "tag:env=test", "--limit", "10", "--offset", "2"},
			action: "DescribeWorkloadIdentityList", request: `{"WorkloadIdentityIds":["wi-1"],"Filters":[{"Name":"tag:env","Values":["test"]}],"Limit":10,"Offset":2}`,
			response: identities, wantData: identities,
		},
		{
			name: "identity token", args: []string{"identity", "token", "create", "--identity-id", "wi-1", "--user-id", "user-1"},
			action: "CreateWorkloadAccessTokenForUserId", request: `{"WorkloadIdentityId":"wi-1","UserId":"user-1"}`,
			response: `{"WorkloadAccessToken":"eyJ-super-secret-token-value"}`, wantData: `{"WorkloadAccessToken":"eyJ-super-secret-token-value"}`,
		},
		{
			name: "provider create", args: []string{"credential", "provider", "create", "--name", "provider", "--type", "OAuth2", "--provider-config", `[{"Key":"client_id","Value":"one"},{"Key":"description","Value":""}]`},
			action: "CreateCredentialProvider", request: `{"Name":"provider","Type":"OAuth2","Config":[{"Key":"client_id","Value":"one"},{"Key":"description","Value":""}]}`,
			response: `{"ProviderId":"agc-1"}`, wantData: `{"ProviderId":"agc-1"}`,
		},
		{
			name: "provider update", args: []string{"credential", "provider", "update", "agc-1", "--provider-config", `[{"Key":"client_id","Value":"two"},{"Key":"description","Value":""}]`},
			action: "UpdateCredentialProvider", request: `{"ProviderId":"agc-1","Config":[{"Key":"client_id","Value":"two"},{"Key":"description","Value":""}]}`,
			response: `{}`, wantData: `{"ProviderId":"agc-1","Updated":true}`,
		},
		{
			name: "provider delete", args: []string{"credential", "provider", "delete", "agc-1"},
			action: "DeleteCredentialProvider", request: `{"ProviderId":"agc-1"}`,
			response: `{}`, wantData: `{"ProviderId":"agc-1","Deleted":true}`,
		},
		{
			name: "provider list", args: []string{"credential", "provider", "list", "--filter", "type=OAuth2"},
			action: "DescribeCredentialProviderList", request: `{"Limit":20,"Offset":0,"Filters":[{"Name":"type","Values":["OAuth2"]}]}`,
			response: `{"ProviderSet":[{"ProviderId":"agc-1","Name":"provider","Type":"OAuth2","Status":"ACTIVE"}],"TotalCount":1}`,
			wantData: `{"ProviderSet":[{"ProviderId":"agc-1","Name":"provider","Type":"OAuth2","Status":"ACTIVE"}],"TotalCount":1}`,
		},
		{
			name: "secret set", args: []string{"credential", "secret", "set", "--credential-provider-id", "agc-1", "--user-id", "user-1", "--secret", "example", "--scope", "read:user", "--overwrite-allowed", "--metadata", `[{"Name":"env","Value":"test"},{"Name":"k","Value":""}]`},
			action: "SetManagedSecret", request: `{"CredentialProviderId":"agc-1","UserId":"user-1","Secret":"example","Scope":"read:user","OverwriteAllowed":true,"Metadata":[{"Name":"env","Value":"test"},{"Name":"k","Value":""}]}`,
			response: `{}`, wantData: `{"CredentialProviderId":"agc-1","UserId":"user-1","Set":true}`,
		},
		{
			name: "secret get", args: []string{"credential", "secret", "get", "--credential-provider-id", "agc-1", "--workload-identity-token", "token", "--scope", "read:user"},
			action: "GetManagedSecret", request: `{"CredentialProviderId":"agc-1","WorkloadIdentityToken":"token","Scope":"read:user"}`,
			response: secret, wantData: secret,
		},
		{
			name: "secret list", args: []string{"credential", "secret", "list", "--credential-provider-id", "agc-1", "--user-ids", "user-1", "--filter", "scope=read:user"},
			action: "DescribeManagedSecretList", request: `{"CredentialProviderId":"agc-1","Limit":20,"Offset":0,"UserIds":["user-1"],"Filters":[{"Name":"scope","Values":["read:user"]}]}`,
			response: secretList, wantData: secretList,
		},
		{
			name: "secret delete by scope", args: []string{"credential", "secret", "delete", "--credential-provider-id", "agc-1", "--user-id", "user-1", "--scope", "read:user"},
			action: "DeleteManagedSecret", request: `{"CredentialProviderId":"agc-1","UserId":"user-1","Scope":"read:user"}`,
			response: `{}`, wantData: `{"CredentialProviderId":"agc-1","UserId":"user-1","Deleted":true}`,
		},
		{
			name: "secret delete all scopes", args: []string{"credential", "secret", "delete", "--credential-provider-id", "agc-1", "--user-id", "user-1"},
			action: "DeleteManagedSecret", request: `{"CredentialProviderId":"agc-1","UserId":"user-1"}`,
			response: `{}`, wantData: `{"CredentialProviderId":"agc-1","UserId":"user-1","Deleted":true}`,
		},
		{
			name: "OAuth2 complete", args: []string{"credential", "oauth2", "complete", "--session-uri", "urn:example:session", "--user-id", "user-1"},
			action: "CompleteOAuth2AccessTokenAuth", request: `{"SessionUri":"urn:example:session","UserId":"user-1"}`,
			response: `{}`, wantData: `{"SessionUri":"urn:example:session","Completed":true}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := strictContractServer(t, tc.action, tc.request, tc.response)
			result := runAGR(t, ts.URL, "", append(tc.args, "-o", "json")...)
			assertContractData(t, result, tc.wantData)
		})
	}
}

func TestMockOAuth2Acquire(t *testing.T) {
	const request = `{"WorkloadIdentityToken":"token","CredentialProviderId":"agc-1","OAuth2Flow":"AUTHORIZATION_CODE"}`
	const initialRequest = `{"WorkloadIdentityToken":"token","CredentialProviderId":"agc-1","OAuth2Flow":"AUTHORIZATION_CODE","Scopes":["read:user","profile"],"OAuth2ReturnUrl":"https://example.com/callback","CustomState":"state","CustomParameters":[{"Key":"prompt","Value":"consent"}],"ForceAuthentication":true}`
	const pollRequest = `{"WorkloadIdentityToken":"token","CredentialProviderId":"agc-1","OAuth2Flow":"AUTHORIZATION_CODE","SessionUri":"urn:example:session"}`
	const initialResponse = `{"AuthorizationUrl":"https://example.com/authorize","SessionUri":"urn:example:session"}`
	const tokenResponse = `{"AccessToken":"access-token-example","ExpiresAt":"2026-01-01T01:00:00Z"}`
	const parameters = `[{"Key":"prompt","Value":"consent"}]`
	baseArgs := []string{"credential", "oauth2", "acquire", "--workload-identity-token", "token", "--credential-provider-id", "agc-1", "--flow", "AUTHORIZATION_CODE"}

	parametersFile := filepath.Join(t.TempDir(), "parameters.json")
	if err := os.WriteFile(parametersFile, []byte(parameters), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, value, stdin string
	}{
		{"inline", parameters, ""},
		{"file", "@" + parametersFile, ""},
		{"stdin", "-", parameters},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := strictContractServer(t, "AcquireOAuth2AccessToken", initialRequest, initialResponse)
			args := append(slices.Clone(baseArgs), "--scopes", "read:user", "--scopes", "profile", "--return-url", "https://example.com/callback",
				"--custom-state", "state", "--custom-parameters", tc.value, "--force-authentication", "-o", "json")
			assertContractData(t, runAGR(t, ts.URL, tc.stdin, args...), initialResponse)
		})
	}
	t.Run("empty custom parameter value", func(t *testing.T) {
		const wantRequest = `{"WorkloadIdentityToken":"token","CredentialProviderId":"agc-1","OAuth2Flow":"AUTHORIZATION_CODE","CustomParameters":[{"Key":"prompt","Value":""}]}`
		ts := strictContractServer(t, "AcquireOAuth2AccessToken", wantRequest, initialResponse)
		args := append(slices.Clone(baseArgs), "--custom-parameters", `[{"Key":"prompt","Value":""}]`, "-o", "json")
		assertContractData(t, runAGR(t, ts.URL, "", args...), initialResponse)
	})

	for _, tc := range []struct {
		name, response string
	}{
		{"IN_PROGRESS", `{"SessionStatus":"IN_PROGRESS","SessionUri":"urn:example:session"}`},
		{"CALLBACK_RECEIVED", `{"SessionStatus":"CALLBACK_RECEIVED","SessionUri":"urn:example:session"}`},
		{"COMPLETED", `{"SessionStatus":"COMPLETED","SessionUri":"urn:example:session","AccessToken":"access-token-example","ExpiresAt":"2026-01-01T01:00:00Z"}`},
		{"FAILED", `{"SessionStatus":"FAILED","SessionUri":"urn:example:session"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := strictContractServer(t, "AcquireOAuth2AccessToken", pollRequest, tc.response)
			args := append(slices.Clone(baseArgs), "--session-uri", "urn:example:session", "-o", "json")
			assertContractData(t, runAGR(t, ts.URL, "", args...), tc.response)
		})
	}

	t.Run("direct token", func(t *testing.T) {
		ts := strictContractServer(t, "AcquireOAuth2AccessToken", request, tokenResponse)
		assertContractData(t, runAGR(t, ts.URL, "", append(slices.Clone(baseArgs), "-o", "json")...), tokenResponse)
	})

	t.Run("polling hint", func(t *testing.T) {
		ts := strictContractServer(t, "AcquireOAuth2AccessToken", request, initialResponse)
		r := runAGR(t, ts.URL, "", baseArgs...)
		assertContractText(t, r, "https://example.com/authorize", "urn:example:session",
			"--session-uri", "--workload-identity-token", "--credential-provider-id", "--flow")
	})
}

func TestMockWorkflowText(t *testing.T) {
	for _, tc := range []struct {
		name, action, request, response, hidden string
		args, want                              []string
	}{
		{
			name: "identity get", action: "DescribeWorkloadIdentityList",
			request:  `{"WorkloadIdentityIds":["wi-1"],"Limit":1}`,
			response: `{"WorkloadIdentitySet":[{"WorkloadIdentityId":"wi-1","Name":"agent","AllowedOAuth2ReturnUrls":[],"Tags":[]}],"TotalCount":1}`,
			args:     []string{"identity", "get", "wi-1"}, want: []string{"wi-1", "agent"},
		},
		{
			name: "identity token masked", action: "CreateWorkloadAccessTokenForUserId",
			request:  `{"WorkloadIdentityId":"wi-1","UserId":"user-1"}`,
			response: `{"WorkloadAccessToken":"eyJ-super-secret-token-value"}`,
			args:     []string{"identity", "token", "create", "--identity-id", "wi-1", "--user-id", "user-1"},
			want:     []string{"..."}, hidden: "eyJ-super-secret-token-value",
		},
		{
			name: "provider list", action: "DescribeCredentialProviderList",
			request:  `{"Limit":20,"Offset":0}`,
			response: `{"ProviderSet":[{"ProviderId":"agc-1","Name":"provider","Type":"OAuth2","Status":"ACTIVE"}],"TotalCount":1}`,
			args:     []string{"credential", "provider", "list"}, want: []string{"agc-1", "OAuth2"},
		},
		{
			name: "secret get masked", action: "GetManagedSecret",
			request:  `{"CredentialProviderId":"agc-1","WorkloadIdentityToken":"token","Scope":"read:user"}`,
			response: `{"Secret":"super-secret-value-1234","Metadata":[{"Name":"env","Value":"test"}]}`,
			args:     []string{"credential", "secret", "get", "--credential-provider-id", "agc-1", "--workload-identity-token", "token", "--scope", "read:user"},
			want:     []string{"****", "Metadata"}, hidden: "super-secret-value-1234",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := strictContractServer(t, tc.action, tc.request, tc.response)
			r := runAGR(t, ts.URL, "", tc.args...)
			assertContractText(t, r, tc.want...)
			if tc.hidden != "" && strings.Contains(r.stdout, tc.hidden) {
				t.Fatalf("text output exposed the full value: %q", r.stdout)
			}
		})
	}
}

func TestMockWorkflowErrors(t *testing.T) {
	for _, tc := range []struct {
		code, kind, action, request, response string
		exit                                  int
		args                                  []string
	}{
		{
			code: "IDENTITY_NOT_FOUND", kind: "not_found", exit: 1, action: "DescribeWorkloadIdentityList",
			request: `{"WorkloadIdentityIds":["wi-missing"],"Limit":1}`, response: `{"WorkloadIdentitySet":[],"TotalCount":0}`,
			args: []string{"identity", "get", "wi-missing"},
		},
		{
			code: "PROVIDER_NOT_FOUND", kind: "not_found", exit: 1, action: "DescribeCredentialProviderList",
			request: `{"ProviderIds":["agc-missing"],"Limit":1}`, response: `{"ProviderSet":[],"TotalCount":0}`,
			args: []string{"credential", "provider", "get", "agc-missing"},
		},
		{
			code: "ResourceNotFound", kind: "not_found", exit: 1, action: "DescribeCredentialProviderList",
			request: `{"ProviderIds":["agc-missing"],"Limit":1}`, response: `{"Error":{"Code":"ResourceNotFound","Message":"Provider not found"}}`,
			args: []string{"credential", "provider", "get", "agc-missing"},
		},
		{
			code: "InvalidParameter", kind: "usage", exit: 2, action: "CreateWorkloadIdentity",
			request: `{"Name":"reserved"}`, response: `{"Error":{"Code":"InvalidParameter","Message":"Name is reserved"}}`,
			args: []string{"identity", "create", "--name", "reserved"},
		},
		{
			code: "AuthFailure.UnauthorizedOperation", kind: "auth", exit: 4, action: "DeleteWorkloadIdentity",
			request: `{"WorkloadIdentityId":"wi-1"}`, response: `{"Error":{"Code":"AuthFailure.UnauthorizedOperation","Message":"Permission denied"}}`,
			args: []string{"identity", "delete", "wi-1"},
		},
	} {
		t.Run(tc.code, func(t *testing.T) {
			ts := strictContractServer(t, tc.action, tc.request, tc.response)
			r := runAGR(t, ts.URL, "", append(tc.args, "-o", "json")...)
			envelope := contractCLIEnvelope(t, r)
			if r.exitCode != tc.exit || envelope.Status != "failed" || envelope.Failure == nil ||
				envelope.Failure.Code != tc.code || envelope.Failure.Kind != tc.kind {
				t.Fatalf("expected %s (%s, exit %d), got exit %d: %s", tc.code, tc.kind, tc.exit, r.exitCode, r.stdout)
			}
			if strings.Contains(tc.response, `"Error"`) && envelope.Failure.Details["RequestId"] != "req-contract" {
				t.Fatalf("Cloud API failure missing RequestId: %s", r.stdout)
			}
		})
	}
}

func TestMockCredentialRejectsInvalidFlags(t *testing.T) {
	acquireArgs := []string{"credential", "oauth2", "acquire", "--workload-identity-token", "token", "--credential-provider-id", "agc-1", "--flow", "AUTHORIZATION_CODE"}
	var requests atomic.Int32
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(ts.Close)
	for _, tc := range []struct {
		name, flag, code, fieldKey string
		args                       []string
	}{
		{"oauth2 acquire", "custom-parameters", "INVALID_JSON_FLAG", "Key", acquireArgs},
		{"secret set metadata", "metadata", "INVALID_JSON_FLAG", "Name",
			[]string{"credential", "secret", "set", "--credential-provider-id", "agc-1", "--user-id", "user-1", "--scope", "read:user", "--secret", "example"}},
		{"provider create", "provider-config", "INVALID_JSON_FLAG", "Key",
			[]string{"credential", "provider", "create", "--name", "example", "--type", "OAuth2"}},
		{"provider update", "provider-config", "INVALID_JSON_FLAG", "Key",
			[]string{"credential", "provider", "update", "agc-1"}},
		{"secret set scope", "scope", "INVALID_REQUEST_INPUT", "",
			[]string{"credential", "secret", "set", "--credential-provider-id", "agc-1", "--user-id", "user-1", "--secret", "example"}},
		{"secret get", "scope", "INVALID_REQUEST_INPUT", "",
			[]string{"credential", "secret", "get", "--credential-provider-id", "agc-1", "--workload-identity-token", "token"}},
		{"secret delete", "scope", "INVALID_REQUEST_INPUT", "",
			[]string{"credential", "secret", "delete", "--credential-provider-id", "agc-1", "--user-id", "user-1"}},
		{"oauth2 complete session", "session-uri", "INVALID_REQUEST_INPUT", "",
			[]string{"credential", "oauth2", "complete", "--user-id", "user-1"}},
		{"oauth2 complete user", "user-id", "INVALID_REQUEST_INPUT", "",
			[]string{"credential", "oauth2", "complete", "--session-uri", "urn:example:session"}},
	} {
		values := []string{"", "   "}
		if tc.fieldKey != "" {
			values = []string{
				fmt.Sprintf(`[{%q:"k","Value":"v","Extra":"x"}]`, tc.fieldKey),
				`null`,
				`[null]`,
				`[{}]`,
				`[{"Value":"v"}]`,
				fmt.Sprintf(`[{%q:"k"}]`, tc.fieldKey),
				fmt.Sprintf(`[{%q:null,"Value":"v"}]`, tc.fieldKey),
				fmt.Sprintf(`[{%q:"k","Value":null}]`, tc.fieldKey),
				fmt.Sprintf(`[{%q:"k","Value":123}]`, tc.fieldKey),
			}
		}
		for _, value := range values {
			t.Run(fmt.Sprintf("%s/%q", tc.name, value), func(t *testing.T) {
				before := requests.Load()
				args := append(slices.Clone(tc.args), "--"+tc.flag, value, "-o", "json")
				r := runAGR(t, ts.URL, "", args...)
				if got := requests.Load() - before; got != 0 {
					t.Errorf("expected no HTTP requests, got %d", got)
				}
				envelope := contractCLIEnvelope(t, r)
				failure := envelope.Failure
				if r.exitCode != 2 || envelope.Status != "failed" || failure == nil ||
					failure.Code != tc.code || failure.Kind != "usage" || !strings.Contains(failure.Message, "--"+tc.flag) {
					t.Fatalf("expected %s for --%s (usage, exit 2), got exit %d: %s", tc.code, tc.flag, r.exitCode, r.stdout)
				}
				if tc.code == "INVALID_JSON_FLAG" && (failure.Details["Field"] != tc.flag || failure.Details["Stage"] != "request_parse") {
					t.Errorf("missing flag context for --%s: %s", tc.flag, r.stdout)
				}
			})
		}
	}
	t.Run("oauth2 acquire missing custom parameters file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing.json")
		before := requests.Load()
		args := append(slices.Clone(acquireArgs), "--custom-parameters", "@"+path, "-o", "json")
		r := runAGR(t, ts.URL, "", args...)
		if got := requests.Load() - before; got != 0 {
			t.Errorf("expected no HTTP requests, got %d", got)
		}
		envelope := contractCLIEnvelope(t, r)
		failure := envelope.Failure
		if r.exitCode != 2 || envelope.Status != "failed" || failure == nil || failure.Code != "INVALID_REQUEST_INPUT" || failure.Kind != "usage" {
			t.Fatalf("expected INVALID_REQUEST_INPUT (usage, exit 2), got exit %d: %s", r.exitCode, r.stdout)
		}
		if failure.Details["Field"] != "custom-parameters" || failure.Details["Path"] != path || failure.Details["Stage"] != "request_input" ||
			!strings.HasPrefix(failure.Message, "failed to read --custom-parameters file ") {
			t.Errorf("missing file and flag context: %s", r.stdout)
		}
	})
}

type contractOutput struct {
	Status  string
	Data    map[string]any
	Failure *struct {
		Code    string
		Kind    string
		Message string
		Details map[string]any
	}
}

func contractCLIEnvelope(t *testing.T, r runResult) contractOutput {
	t.Helper()
	var envelope contractOutput
	if err := json.Unmarshal([]byte(r.stdout), &envelope); err != nil || r.stderr != "" {
		t.Fatalf("invalid JSON output (exit %d): %v\nstdout: %s\nstderr: %s", r.exitCode, err, r.stdout, r.stderr)
	}
	return envelope
}

func assertContractData(t *testing.T, r runResult, want string) {
	t.Helper()
	envelope := contractCLIEnvelope(t, r)
	wantData := jsonObject(t, want)
	if r.exitCode != 0 || envelope.Status != "succeeded" || envelope.Failure != nil || !reflect.DeepEqual(envelope.Data, wantData) {
		t.Fatalf("expected successful data %s, got exit %d: %s", want, r.exitCode, r.stdout)
	}
}

func assertContractText(t *testing.T, r runResult, want ...string) {
	t.Helper()
	if r.exitCode != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", r.exitCode, r.stdout, r.stderr)
	}
	for _, fragment := range want {
		if !strings.Contains(r.stdout, fragment) {
			t.Errorf("output missing %q: %s", fragment, r.stdout)
		}
	}
}
