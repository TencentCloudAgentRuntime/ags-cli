package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

var configEnvVars = []string{
	"AGR_OUTPUT",
	"AGR_REGION",
	"AGR_DOMAIN",
	"AGR_CLOUD_ENDPOINT",
	"TENCENTCLOUD_SECRET_ID",
	"TENCENTCLOUD_SECRET_KEY",
	"TENCENTCLOUD_TOKEN",
	"AGR_SANDBOX_DEFAULT_USER",
}

// isolateConfig points HOME at an empty directory and clears every recognized
// environment variable so a case observes nothing but what it sets up.
func isolateConfig(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, key := range configEnvVars {
		t.Setenv(key, "")
	}
	config.SetConfigFile("")
	t.Cleanup(func() { config.SetConfigFile("") })
	return home
}

// writeConfig writes body to a config file and returns its path.
func writeConfig(t *testing.T, body string, perm os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), perm); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if runtime.GOOS != "windows" {
		// WriteFile applies the umask, so pin the mode the case asserts on.
		if err := os.Chmod(path, perm); err != nil {
			t.Fatalf("chmod config: %v", err)
		}
	}
	return path
}

func requireUnixConfigPermissions(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix file mode permissions are not enforced on Windows")
	}
}

func initOK(t *testing.T, path string) {
	t.Helper()
	config.SetConfigFile(path)
	if err := config.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
}

func TestConfigDefaultsOnly(t *testing.T) {
	isolateConfig(t)
	initOK(t, "")

	cfg := config.Get()
	if cfg.Output != "text" || cfg.Region != "ap-guangzhou" || cfg.Domain != "tencentags.com" {
		t.Fatalf("defaults = %#v", cfg)
	}
	if cfg.CloudEndpoint != "" || cfg.Auth != (config.AuthConfig{}) || cfg.Sandbox.DefaultUser != "" {
		t.Fatalf("unexpected non-default values: %#v", cfg)
	}
	for key, want := range map[string]string{
		"output":         "default",
		"region":         "default",
		"domain":         "default",
		"cloud_endpoint": "default",
		"secret_id":      "",
		"secret_key":     "",
		"token":          "",
		"default_user":   "default",
	} {
		if got := config.GetSource(key); got != want {
			t.Errorf("source[%s] = %q, want %q", key, got, want)
		}
	}
	if config.ConfigFileFound() || config.ConfigFileLoaded() {
		t.Fatal("no config file should be found or loaded")
	}
	if warning := config.CheckConfigFilePermissions(); warning != "" {
		t.Fatalf("permission warning without a file: %q", warning)
	}
}

func TestConfigFileValues(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `
output = "json"
region = "ap-shanghai"
domain = "example.test"
cloud_endpoint = "ags.example.test"

# Legacy keys must be ignored, matching viper.
backend = "local"
api_key = "legacy-key"

[auth]
secret_id = "file-id"
secret_key = "file-key"
token = "file-token"

[sandbox]
default_user = "sandbox-user"
`, 0o600)
	initOK(t, path)

	cfg := config.Get()
	if cfg.Output != "json" || cfg.Region != "ap-shanghai" || cfg.Domain != "example.test" || cfg.CloudEndpoint != "ags.example.test" {
		t.Fatalf("file values = %#v", cfg)
	}
	if cfg.Auth.SecretID != "file-id" || cfg.Auth.SecretKey != "file-key" || cfg.Auth.Token != "file-token" {
		t.Fatalf("file credentials = %#v", cfg.Auth)
	}
	if cfg.Sandbox.DefaultUser != "sandbox-user" {
		t.Fatalf("default_user = %q", cfg.Sandbox.DefaultUser)
	}
	if got := config.Resolve(config.Snapshot()).Sandbox.DefaultUser; got != "sandbox-user" {
		t.Fatalf("snapshot lost the configured sandbox user: %q", got)
	}
	if config.GetToken() != "file-token" {
		t.Fatalf("token = %q", config.GetToken())
	}
	for key, want := range map[string]string{
		"output":         "config output",
		"region":         "config region",
		"domain":         "config domain",
		"cloud_endpoint": "config cloud_endpoint",
		"secret_id":      "config auth.secret_id",
		"secret_key":     "config auth.secret_key",
		"token":          "config auth.token",
		"default_user":   "config sandbox.default_user",
	} {
		if got := config.GetSource(key); got != want {
			t.Errorf("source[%s] = %q, want %q", key, got, want)
		}
	}
	if !config.ConfigFileFound() || !config.ConfigFileLoaded() {
		t.Fatal("file should be found and loaded")
	}
	if got := config.ConfigFilePath(); got != path {
		t.Fatalf("ConfigFilePath = %q, want %q", got, path)
	}
}

func TestConfigFileKeysAreCaseInsensitive(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `
REGION = "ap-shanghai"

[AUTH]
SECRET_ID = "upper-id"
`, 0o600)
	initOK(t, path)

	if got := config.GetRegion(); got != "ap-shanghai" {
		t.Fatalf("region = %q", got)
	}
	if got := config.GetSecretID(); got != "upper-id" {
		t.Fatalf("secret id = %q", got)
	}
	// Sources report the canonical lowercase key even when TOML spelled it differently.
	if got := config.GetSource("region"); got != "config region" {
		t.Fatalf("region source = %q", got)
	}
	if got := config.GetSource("secret_id"); got != "config auth.secret_id" {
		t.Fatalf("secret id source = %q", got)
	}
}

func TestConfigMergesCaseVariantTables(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `
[auth]

[Auth]
secret_id = "variant-id"
`, 0o600)
	initOK(t, path)

	if got, src := config.GetSecretID(), config.GetSource("secret_id"); got != "variant-id" || src != "config auth.secret_id" {
		t.Fatalf("secret id = %q from %q", got, src)
	}
}

func TestConfigLowercaseKeysWinCollisions(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `
region = "ap-shanghai"
Region = "ap-beijing"

[auth]
SECRET_ID = "upper-id"

[Auth]
secret_id = "lower-id"
`, 0o600)
	initOK(t, path)

	if got := config.GetRegion(); got != "ap-shanghai" {
		t.Fatalf("region = %q, want ap-shanghai", got)
	}
	if got := config.GetSecretID(); got != "lower-id" {
		t.Fatalf("secret id = %q, want lower-id", got)
	}
}

func TestConfigQuotedDottedKeys(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `
"AUTH.SECRET_ID" = "dotted-id"
"auth.secret_key" = "dotted-key"

[auth]
secret_key = "nested-key"
`, 0o600)
	initOK(t, path)

	if got, src := config.GetSecretID(), config.GetSource("secret_id"); got != "dotted-id" || src != "config auth.secret_id" {
		t.Fatalf("secret id = %q from %q", got, src)
	}
	if got, src := config.GetSecretKey(), config.GetSource("secret_key"); got != "nested-key" || src != "config auth.secret_key" {
		t.Fatalf("secret key = %q from %q", got, src)
	}
}

func TestConfigEnvOnly(t *testing.T) {
	isolateConfig(t)
	t.Setenv("AGR_OUTPUT", "ndjson")
	t.Setenv("AGR_REGION", "ap-beijing")
	t.Setenv("AGR_DOMAIN", "env.test")
	t.Setenv("AGR_CLOUD_ENDPOINT", "ags.env.test")
	t.Setenv("TENCENTCLOUD_SECRET_ID", "env-id")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "env-key")
	t.Setenv("TENCENTCLOUD_TOKEN", "env-token")
	t.Setenv("AGR_SANDBOX_DEFAULT_USER", "env-user")
	initOK(t, "")

	cfg := config.Get()
	if cfg.Output != "ndjson" || cfg.Region != "ap-beijing" || cfg.Domain != "env.test" || cfg.CloudEndpoint != "ags.env.test" {
		t.Fatalf("env values = %#v", cfg)
	}
	if cfg.Auth.SecretID != "env-id" || cfg.Auth.SecretKey != "env-key" || cfg.Auth.Token != "env-token" {
		t.Fatalf("env credentials = %#v", cfg.Auth)
	}
	if cfg.Sandbox.DefaultUser != "env-user" {
		t.Fatalf("default_user = %q", cfg.Sandbox.DefaultUser)
	}
	for key, want := range map[string]string{
		"output":         "AGR_OUTPUT",
		"region":         "AGR_REGION",
		"domain":         "AGR_DOMAIN",
		"cloud_endpoint": "AGR_CLOUD_ENDPOINT",
		"secret_id":      "TENCENTCLOUD_SECRET_ID",
		"secret_key":     "TENCENTCLOUD_SECRET_KEY",
		"token":          "TENCENTCLOUD_TOKEN",
		"default_user":   "AGR_SANDBOX_DEFAULT_USER",
	} {
		if got := config.GetSource(key); got != want {
			t.Errorf("source[%s] = %q, want %q", key, got, want)
		}
	}
	// Credentials from the environment must not implicate the config file.
	if warning := config.CheckConfigFilePermissions(); warning != "" {
		t.Fatalf("env credentials should not warn: %q", warning)
	}
}

func TestConfigEnvCredentialsDoNotWarnAboutWorldReadableFile(t *testing.T) {
	requireUnixConfigPermissions(t)
	isolateConfig(t)
	path := writeConfig(t, "region = \"ap-shanghai\"\n", 0o644)
	t.Setenv("TENCENTCLOUD_SECRET_ID", "env-id")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "env-key")
	initOK(t, path)

	if got := config.GetSecretID(); got != "env-id" {
		t.Fatalf("secret id = %q", got)
	}
	if warning := config.CheckConfigFilePermissions(); warning != "" {
		t.Fatalf("world-readable file without credentials should not warn: %q", warning)
	}
}

func TestConfigEnvOverrideSkipsFileTypeValidation(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `[auth]
secret_id = ["fixture-id"]
`, 0o600)
	t.Setenv("TENCENTCLOUD_SECRET_ID", "env-id")
	initOK(t, path)

	if got, src := config.GetSecretID(), config.GetSource("secret_id"); got != "env-id" || src != "TENCENTCLOUD_SECRET_ID" {
		t.Fatalf("secret id = %q from %q", got, src)
	}
}

func TestConfigReadsHomeConfigFile(t *testing.T) {
	home := isolateConfig(t)
	agrDir := filepath.Join(home, ".agr")
	if err := os.MkdirAll(agrDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(agrDir, "config.toml")
	if err := os.WriteFile(path, []byte("region = \"ap-shanghai\"\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	initOK(t, "")

	if got, src := config.GetRegion(), config.GetSource("region"); got != "ap-shanghai" || src != "config region" {
		t.Fatalf("home config = %q from %q", got, src)
	}
	if got := config.ConfigFilePath(); got != path {
		t.Fatalf("ConfigFilePath = %q, want %q", got, path)
	}
	if !config.ConfigFileFound() || !config.ConfigFileLoaded() {
		t.Fatal("home config file should be found and loaded")
	}
}

func TestConfigPrecedenceFlagOverEnvOverFile(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, "region = \"ap-shanghai\"\noutput = \"json\"\n", 0o600)
	t.Setenv("AGR_REGION", "ap-beijing")
	t.Setenv("AGR_OUTPUT", "ndjson")
	initOK(t, path)

	if got, src := config.GetRegion(), config.GetSource("region"); got != "ap-beijing" || src != "AGR_REGION" {
		t.Fatalf("env over file = %q from %q", got, src)
	}
	if got, src := config.GetOutput(), config.GetSource("output"); got != "ndjson" || src != "AGR_OUTPUT" {
		t.Fatalf("env over file output = %q from %q", got, src)
	}
	// A key set nowhere still resolves to its default.
	if got, src := config.GetDomain(), config.GetSource("domain"); got != "tencentags.com" || src != "default" {
		t.Fatalf("default fallback = %q from %q", got, src)
	}

	config.SetRegion("ap-nanjing")
	config.SetOutput("text")
	if got, src := config.GetRegion(), config.GetSource("region"); got != "ap-nanjing" || src != "flag" {
		t.Fatalf("flag over env = %q from %q", got, src)
	}
	if got, src := config.GetOutput(), config.GetSource("output"); got != "text" || src != "flag" {
		t.Fatalf("flag over env output = %q from %q", got, src)
	}
}

func TestConfigEmptyEnvDoesNotOverrideFile(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, "region = \"ap-shanghai\"\n[auth]\nsecret_id = \"file-id\"\n", 0o600)
	t.Setenv("AGR_REGION", "")
	t.Setenv("TENCENTCLOUD_SECRET_ID", "")
	initOK(t, path)

	if got, src := config.GetRegion(), config.GetSource("region"); got != "ap-shanghai" || src != "config region" {
		t.Fatalf("empty env overrode file = %q from %q", got, src)
	}
	if got, src := config.GetSecretID(), config.GetSource("secret_id"); got != "file-id" || src != "config auth.secret_id" {
		t.Fatalf("empty env overrode credentials = %q from %q", got, src)
	}
}

func TestConfigExplicitEmptyValueKeepsConfigSource(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, "region = \"\"\noutput = \"\"\n[auth]\nsecret_id = \"\"\n[sandbox]\ndefault_user = \"\"\n", 0o600)
	initOK(t, path)

	if got := config.Resolve(config.Snapshot()).Sandbox.DefaultUser; got != "" {
		t.Fatalf("empty sandbox.default_user should leave the user unset, got %q", got)
	}
	if src := config.GetSource("default_user"); src != "config sandbox.default_user" {
		t.Fatalf("empty default_user source = %q", src)
	}

	// An explicit empty value falls back to the default but keeps InConfig provenance.
	if got, src := config.GetRegion(), config.GetSource("region"); got != "ap-guangzhou" || src != "config region" {
		t.Fatalf("empty region = %q from %q", got, src)
	}
	if got, src := config.GetOutput(), config.GetSource("output"); got != "text" || src != "config output" {
		t.Fatalf("empty output = %q from %q", got, src)
	}
	if got, src := config.GetSecretID(), config.GetSource("secret_id"); got != "" || src != "config auth.secret_id" {
		t.Fatalf("empty secret id = %q from %q", got, src)
	}
}

func TestConfigPermissionWarningTracksCredentialKeys(t *testing.T) {
	requireUnixConfigPermissions(t)
	isolateConfig(t)

	withCreds := writeConfig(t, "[auth]\nsecret_id = \"id\"\nsecret_key = \"key\"\n", 0o644)
	initOK(t, withCreds)
	if warning := config.CheckConfigFilePermissions(); !strings.Contains(warning, "readable by group or others") {
		t.Fatalf("expected permission warning, got %q", warning)
	}

	// An explicitly empty credential value is still a credential key in the file.
	emptyCreds := writeConfig(t, "region = \"ap-shanghai\"\n[auth]\nsecret_id = \"\"\n", 0o644)
	initOK(t, emptyCreds)
	if warning := config.CheckConfigFilePermissions(); !strings.Contains(warning, "readable by group or others") {
		t.Fatalf("expected warning for an empty credential key, got %q", warning)
	}

	for _, body := range []string{
		"[auth]\n[Auth]\nsecret_id = \"fixture-id\"\n",
		"\"auth.secret_id\" = \"fixture-id\"\n",
	} {
		initOK(t, writeConfig(t, body, 0o644))
		if warning := config.CheckConfigFilePermissions(); !strings.Contains(warning, "readable by group or others") {
			t.Fatalf("expected warning for a case-variant or dotted credential key, got %q", warning)
		}
	}

	tight := writeConfig(t, "[auth]\nsecret_id = \"id\"\n", 0o600)
	initOK(t, tight)
	if warning := config.CheckConfigFilePermissions(); warning != "" {
		t.Fatalf("0600 credentials should not warn: %q", warning)
	}
}

func TestConfigCredentialWarningSurvivesDecodeError(t *testing.T) {
	requireUnixConfigPermissions(t)
	isolateConfig(t)
	path := writeConfig(t, `region = ["ap-shanghai"]

[auth]
secret_id = "fixture-id"
`, 0o644)
	config.SetConfigFile(path)
	if err := config.Init(); err == nil || output.ClassifyError(err).Failure.Details["Stage"] != "config_decode" {
		t.Fatalf("Init = %v, want config_decode", err)
	}
	if warning := config.CheckConfigFilePermissions(); !strings.Contains(warning, "readable by group or others") {
		t.Fatalf("expected permission warning after config_decode, got %q", warning)
	}
}

func TestConfigReinitResetsFileState(t *testing.T) {
	requireUnixConfigPermissions(t)
	isolateConfig(t)

	creds := writeConfig(t, "[auth]\nsecret_id = \"id\"\nsecret_key = \"key\"\n", 0o644)
	initOK(t, creds)
	if !config.ConfigFileLoaded() || !config.ConfigFileFound() {
		t.Fatal("credential file should be loaded")
	}
	if warning := config.CheckConfigFilePermissions(); warning == "" {
		t.Fatal("expected a permission warning for the credential file")
	}

	// Reloading a file without credentials must clear the earlier state.
	plain := writeConfig(t, "region = \"ap-shanghai\"\n", 0o644)
	initOK(t, plain)
	if warning := config.CheckConfigFilePermissions(); warning != "" {
		t.Fatalf("stale credential state after re-Init: %q", warning)
	}
	if got := config.GetSecretID(); got != "" {
		t.Fatalf("stale secret id after re-Init: %q", got)
	}
	if got, src := config.GetRegion(), config.GetSource("region"); got != "ap-shanghai" || src != "config region" {
		t.Fatalf("region after re-Init = %q from %q", got, src)
	}

	// Removing the file entirely must also reset the seen/used state.
	initOK(t, "")
	if config.ConfigFileFound() || config.ConfigFileLoaded() {
		t.Fatal("state leaked after loading a missing file")
	}
	if warning := config.CheckConfigFilePermissions(); warning != "" {
		t.Fatalf("stale warning after missing file: %q", warning)
	}
}

func TestConfigCoercesScalarsToStrings(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `
region = true
domain = 12.5

[sandbox]
default_user = 1000
`, 0o600)
	initOK(t, path)

	for _, tc := range []struct{ key, got, want string }{
		{"region", config.GetRegion(), "true"},
		{"domain", config.GetDomain(), "12.5"},
		{"default_user", config.GetSandboxUser(), "1000"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.key, tc.got, tc.want)
		}
	}
}

func TestConfigDecodeErrorsAreValueFree(t *testing.T) {
	for _, tc := range []struct {
		name, body, field, expected, gotType, secret string
	}{
		{"table expected for auth", "auth = \"secret-val\"\n", "auth", "table", "string", "secret-val"},
		{"table expected for sandbox", "sandbox = \"bad\"\n", "sandbox", "table", "string", "bad"},
		{"array instead of string", "[auth]\nsecret_id = [\"secret-val\"]\n", "auth.secret_id", "string", "[]interface {}", "secret-val"},
		{"map instead of string", "[auth]\nsecret_id = { value = \"secret-val\" }\n", "auth.secret_id", "string", "map[string]interface {}", "secret-val"},
		{"datetime instead of string", "[auth]\nsecret_id = 2026-12-08T10:20:30Z\n", "auth.secret_id", "string", "time.Time", "2026-12-08"},
		{"local date instead of string", "[auth]\nsecret_id = 2026-12-08\n", "auth.secret_id", "string", "toml.LocalDate", "2026-12-08"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateConfig(t)
			path := writeConfig(t, tc.body, 0o600)
			config.SetConfigFile(path)
			err := config.Init()
			if err == nil {
				t.Fatal("expected a decode failure")
			}

			failure := output.ClassifyError(err).Failure
			if failure.Details["Stage"] != "config_decode" {
				t.Fatalf("stage = %v", failure.Details["Stage"])
			}
			if failure.Details["Path"] != path {
				t.Fatalf("path = %v, want %s", failure.Details["Path"], path)
			}
			want := "failed to parse config file: field " + `"` + tc.field + `"` + " expected type '" + tc.expected + "', got unconvertible type '" + tc.gotType + "'"
			if err.Error() != want {
				t.Fatalf("error = %q, want %q", err, want)
			}
			for cause := error(err); cause != nil; cause = errors.Unwrap(cause) {
				if strings.Contains(cause.Error(), tc.secret) {
					t.Fatalf("config value leaked: %q", cause.Error())
				}
			}
		})
	}
}

func TestConfigParseErrorReportsPosition(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, "region = \"ap-shanghai\"\n[broken\n", 0o600)
	config.SetConfigFile(path)
	err := config.Init()
	if err == nil {
		t.Fatal("expected a parse failure")
	}

	failure := output.ClassifyError(err).Failure
	if failure.Details["Stage"] != "config_parse" {
		t.Fatalf("stage = %v", failure.Details["Stage"])
	}
	if failure.Details["Path"] != path {
		t.Fatalf("path = %v, want %s", failure.Details["Path"], path)
	}
	if _, ok := failure.Details["Line"]; !ok {
		t.Fatalf("missing Line: %#v", failure.Details)
	}
	if _, ok := failure.Details["Column"]; !ok {
		t.Fatalf("missing Column: %#v", failure.Details)
	}
}

func TestConfigFileStateAfterLoadError(t *testing.T) {
	for _, tc := range []struct {
		stage, body   string
		found, loaded bool
	}{
		{"config_parse", "[auth\n", false, false},
		{"config_decode", "region = []\n", true, true},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			isolateConfig(t)
			initOK(t, writeConfig(t, "[auth]\nsecret_id = \"fixture-id\"\n", 0o600))
			path := writeConfig(t, tc.body, 0o600)
			config.SetConfigFile(path)
			if err := config.Init(); err == nil || output.ClassifyError(err).Failure.Details["Stage"] != tc.stage {
				t.Fatalf("Init = %v, want %s", err, tc.stage)
			}
			if found, loaded := config.ConfigFileFound(), config.ConfigFileLoaded(); found != tc.found || loaded != tc.loaded {
				t.Fatalf("found=%v loaded=%v, want found=%v loaded=%v", found, loaded, tc.found, tc.loaded)
			}
		})
	}
}

func TestConfigExplicitMissingFileIsAnError(t *testing.T) {
	isolateConfig(t)
	// No HOME config file: an explicit path must still be treated as an error.
	missing := filepath.Join(t.TempDir(), "absent.toml")
	config.SetConfigFile(missing)
	err := config.Init()
	if err == nil {
		t.Fatal("expected a read failure for an explicit missing path")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing os.ErrNotExist in %v", err)
	}
	failure := output.ClassifyError(err).Failure
	if failure.Details["Stage"] != "config_read" || failure.Details["Path"] != missing {
		t.Fatalf("read context: %#v", failure)
	}
	if config.ConfigFileFound() || config.ConfigFileLoaded() {
		t.Fatal("a missing explicit file is neither found nor loaded")
	}
}

func TestConfigDefaultDirectoryIsIgnored(t *testing.T) {
	home := isolateConfig(t)
	path := filepath.Join(home, ".agr", "config.toml")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	t.Setenv("AGR_REGION", "ap-beijing")
	initOK(t, "")
	if got := config.GetRegion(); got != "ap-beijing" {
		t.Fatalf("region = %q, want ap-beijing", got)
	}
	if config.ConfigFileFound() || config.ConfigFileLoaded() {
		t.Fatal("a directory at the default path should be ignored")
	}

	config.SetConfigFile(path)
	assertConfigReadError(t, path, config.Init())
}

func TestConfigDefaultParentFileIsIgnored(t *testing.T) {
	home := isolateConfig(t)
	parent := filepath.Join(home, ".agr")
	if err := os.WriteFile(parent, []byte("not a directory\n"), 0o600); err != nil {
		t.Fatalf("write parent file: %v", err)
	}
	t.Setenv("AGR_REGION", "ap-shanghai")
	initOK(t, "")
	if got := config.GetRegion(); got != "ap-shanghai" {
		t.Fatalf("region = %q, want ap-shanghai", got)
	}
	if got := config.GetSource("region"); got != "AGR_REGION" {
		t.Fatalf("region source = %q, want AGR_REGION", got)
	}
	if config.ConfigFileFound() || config.ConfigFileLoaded() {
		t.Fatal("a non-directory default parent path should be ignored")
	}

	path := filepath.Join(parent, "config.toml")
	config.SetConfigFile(path)
	assertConfigReadError(t, path, config.Init())
}

func TestConfigEmptyFileLoadsDefaults(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, "", 0o600)
	initOK(t, path)

	if !config.ConfigFileFound() || !config.ConfigFileLoaded() {
		t.Fatal("an empty config file should be marked found and loaded")
	}
	if config.ConfigFilePath() != path {
		t.Fatalf("ConfigFilePath() = %q, want %q", config.ConfigFilePath(), path)
	}
	if got := config.GetOutput(); got != "text" {
		t.Fatalf("output = %q, want text", got)
	}
	if got := config.GetRegion(); got != "ap-guangzhou" {
		t.Fatalf("region = %q, want ap-guangzhou", got)
	}
	if got := config.GetDomain(); got != "tencentags.com" {
		t.Fatalf("domain = %q, want tencentags.com", got)
	}
	if got := config.GetCloudEndpoint(); got != "ags.tencentcloudapi.com" {
		t.Fatalf("cloud_endpoint = %q, want ags.tencentcloudapi.com", got)
	}
	if got := config.GetSource("region"); got != "default" {
		t.Fatalf("region source = %q, want default", got)
	}
	if got := config.GetSource("secret_id"); got != "" {
		t.Fatalf("secret_id source = %q, want empty", got)
	}
	if warning := config.CheckConfigFilePermissions(); warning != "" {
		t.Fatalf("empty config should not warn about permissions: %q", warning)
	}
}

func TestConfigDefaultSymlinkAndBrokenSymlink(t *testing.T) {
	home := isolateConfig(t)
	dir := filepath.Join(home, ".agr")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	target := filepath.Join(t.TempDir(), "target.toml")
	if err := os.WriteFile(target, []byte("region = \"ap-shanghai\"\n\n[auth]\nsecret_id = \"sym-id\"\n"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(target, 0o644); err != nil {
			t.Fatalf("chmod target: %v", err)
		}
	}
	linkPath := filepath.Join(dir, "config.toml")
	if err := os.Symlink(target, linkPath); err != nil {
		t.Skipf("symlink unsupported in this environment: %v", err)
	}

	initOK(t, "")
	if !config.ConfigFileFound() || !config.ConfigFileLoaded() {
		t.Fatal("symlink to regular config file should be found and loaded")
	}
	if got := config.GetRegion(); got != "ap-shanghai" {
		t.Fatalf("region = %q, want ap-shanghai", got)
	}
	if got := config.GetSecretID(); got != "sym-id" {
		t.Fatalf("secret_id = %q, want sym-id", got)
	}
	if runtime.GOOS != "windows" {
		if warning := config.CheckConfigFilePermissions(); !strings.Contains(warning, "chmod 600") {
			t.Fatalf("expected permission warning for symlink to 0644 credential file, got %q", warning)
		}
	}

	if err := os.Remove(target); err != nil {
		t.Fatalf("remove target: %v", err)
	}
	t.Setenv("AGR_REGION", "ap-beijing")
	initOK(t, "")
	if config.ConfigFileFound() || config.ConfigFileLoaded() {
		t.Fatal("broken default symlink should be ignored")
	}
	if got := config.GetRegion(); got != "ap-beijing" {
		t.Fatalf("region = %q, want ap-beijing", got)
	}
	if got := config.GetSource("region"); got != "AGR_REGION" {
		t.Fatalf("region source = %q, want AGR_REGION", got)
	}

	config.SetConfigFile(linkPath)
	assertConfigReadError(t, linkPath, config.Init())
}

func TestConfigUnsearchableDefaultDirIsIgnored(t *testing.T) {
	requireUnixConfigPermissions(t)
	home := isolateConfig(t)
	dir := filepath.Join(home, ".agr")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("region = \"ap-shanghai\"\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.Chmod(dir, 0o600); err != nil {
		t.Fatalf("chmod config directory: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Errorf("restore config directory permissions: %v", err)
		}
	})
	if _, err := os.Stat(path); err == nil {
		t.Skip("process can access the unsearchable directory")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("stat config = %v, want permission denied", err)
	}

	initOK(t, "")
	if got := config.GetRegion(); got != "ap-guangzhou" {
		t.Fatalf("region = %q, want ap-guangzhou", got)
	}
	if config.ConfigFileFound() || config.ConfigFileLoaded() {
		t.Fatal("an unsearchable default directory should be ignored")
	}

	config.SetConfigFile(path)
	assertConfigReadError(t, path, config.Init())
}

func TestConfigUnreadableFileIsAnError(t *testing.T) {
	requireUnixConfigPermissions(t)
	home := isolateConfig(t)
	path := filepath.Join(home, ".agr", "config.toml")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte("region = \"ap-shanghai\"\n"), 0o000); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("process can read the unreadable file")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("read config = %v, want permission denied", err)
	}
	for _, configPath := range []string{"", path} {
		config.SetConfigFile(configPath)
		assertConfigReadError(t, path, config.Init())
	}
}

func assertConfigReadError(t *testing.T, path string, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected a config_read failure")
	}
	failure := output.ClassifyError(err).Failure
	if failure.Details["Stage"] != "config_read" || failure.Details["Path"] != path {
		t.Fatalf("read context: %#v", failure)
	}
	if config.ConfigFileFound() || config.ConfigFileLoaded() {
		t.Fatal("a read failure should leave the file state unset")
	}
}
