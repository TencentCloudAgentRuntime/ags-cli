package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveRegionUsesProvidedDefault(t *testing.T) {
	isolateAGRConfigHome(t)
	t.Setenv("AGR_REGION", "")

	if got := ResolveRegion("ap-shanghai"); got != "ap-shanghai" {
		t.Fatalf("ResolveRegion() = %q, want ap-shanghai", got)
	}
}

func TestResolveRegionUsesEnvironmentOverride(t *testing.T) {
	isolateAGRConfigHome(t)
	t.Setenv("AGR_REGION", "ap-beijing")

	if got := ResolveRegion("ap-shanghai"); got != "ap-beijing" {
		t.Fatalf("ResolveRegion() = %q, want ap-beijing", got)
	}
}

func TestResolveRegionUsesConfigFileOverride(t *testing.T) {
	t.Setenv("AGR_REGION", "")
	writeUserAGRConfig(t, "region = \"ap-chengdu\"\n")

	if got := ResolveRegion("ap-shanghai"); got != "ap-chengdu" {
		t.Fatalf("ResolveRegion() = %q, want ap-chengdu", got)
	}
}

func TestLoadUserAGRConfigConvertsDatetime(t *testing.T) {
	for _, tc := range []struct{ name, value, want string }{
		{"offset datetime", "2026-12-08T10:20:30Z", "2026-12-08 10:20:30 +0000 UTC"},
		{"local date", "2026-12-08", "2026-12-08"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeUserAGRConfig(t, "[auth]\nsecret_id = "+tc.value+"\n")
			if got := loadUserAGRConfig().SecretID; got != tc.want {
				t.Fatalf("SecretID = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLoadUserAGRConfigKeepsValidSiblings(t *testing.T) {
	writeUserAGRConfig(t, `
region = "ap-chengdu"

[auth]
secret_id = "fixture-id"
secret_key = ["unconvertible"]
`)
	cfg := loadUserAGRConfig()
	if cfg.Region != "ap-chengdu" || cfg.SecretID != "fixture-id" || cfg.SecretKey != "" {
		t.Fatalf("region = %q, secret id = %q, secret key = %q", cfg.Region, cfg.SecretID, cfg.SecretKey)
	}
}

func TestLoadUserAGRConfigMergesCaseVariantTables(t *testing.T) {
	writeUserAGRConfig(t, `
[auth]
secret_key = "fixture-key"

[Auth]
SECRET_ID = "fixture-id"
`)
	cfg := loadUserAGRConfig()
	if cfg.SecretID != "fixture-id" || cfg.SecretKey != "fixture-key" {
		t.Fatalf("secret id = %q, secret key = %q", cfg.SecretID, cfg.SecretKey)
	}
}

func TestLoadUserAGRConfigReadsQuotedDottedKeys(t *testing.T) {
	writeUserAGRConfig(t, `
"AUTH.SECRET_ID" = "dotted-id"
"auth.secret_key" = "dotted-key"

[Auth]
secret_key = "nested-key"
`)
	cfg := loadUserAGRConfig()
	if cfg.SecretID != "dotted-id" || cfg.SecretKey != "nested-key" {
		t.Fatalf("secret id = %q, secret key = %q", cfg.SecretID, cfg.SecretKey)
	}
}

func isolateAGRConfigHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func writeUserAGRConfig(t *testing.T, body string) {
	t.Helper()
	configDir := filepath.Join(isolateAGRConfigHome(t), ".agr")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatalf("create config directory: %v", err)
	}
	configPath := filepath.Join(configDir, "config.toml")
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}
