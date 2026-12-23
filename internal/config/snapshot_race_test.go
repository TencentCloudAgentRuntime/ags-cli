package config

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestDataPlaneDomainDefaults(t *testing.T) {
	for _, tc := range []struct {
		cfg              Config
		domain, regional string
	}{
		{Config{}, defaultDomain, defaultRegion + "." + defaultDomain},
		{Config{Region: "ap-shanghai"}, defaultDomain, "ap-shanghai." + defaultDomain},
		{Config{Domain: "example.test"}, "example.test", defaultRegion + ".example.test"},
	} {
		c := tc.cfg
		if c.DataPlaneDomain() != tc.domain || c.DataPlaneRegionDomain() != tc.regional || c != tc.cfg {
			t.Errorf("unexpected domain or mutated input for %+v", tc.cfg)
		}
	}
}

func TestResolvePartialConfig(t *testing.T) {
	t.Setenv("TENCENTCLOUD_TOKEN", "process-token")
	supplied := Config{Auth: AuthConfig{SecretID: "id", SecretKey: "key"}}
	before := supplied
	resolved := Resolve(&supplied)
	if err := resolved.Validate(); err != nil {
		t.Fatal(err)
	}
	if resolved.Output != "text" || resolved.DataPlaneRegionDomain() != defaultRegion+"."+defaultDomain {
		t.Errorf("incomplete defaults: %q %q", resolved.Output, resolved.DataPlaneRegionDomain())
	}
	if supplied != before || resolved.Auth != before.Auth {
		t.Error("changed caller config or inherited process credentials")
	}
	supplied.Auth.Token = "later-token"
	if resolved.Auth != before.Auth {
		t.Error("caller mutation changed resolved credentials")
	}
}

func TestConcurrentConfigFileMetadata(t *testing.T) {
	isolateProcessConfig(t)
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[auth]\ntoken='fixture'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetConfigFile(path)
	if err := Init(); err != nil {
		t.Fatal(err)
	}
	wantWarning := CheckConfigFilePermissions()
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 20 {
			if err := Init(); err != nil {
				t.Error(err)
			}
		}
	})
	for range 100 {
		SetConfigFile(path)
		if ConfigFilePath() != path || !ConfigFileFound() || !ConfigFileLoaded() || CheckConfigFilePermissions() != wantWarning {
			t.Error("observed incomplete config file metadata")
			break
		}
	}
	wg.Wait()
}

func isolateProcessConfig(t *testing.T) {
	t.Helper()
	cfgMu.Lock()
	prevCfg := cfg
	prevSources := sources
	previous, used, seen, keys := cfgFile, configFileUsed, configFileSeen, configFileKeys
	cfg = nil
	sources = nil
	cfgMu.Unlock()
	t.Cleanup(func() {
		cfgMu.Lock()
		cfg = prevCfg
		sources = prevSources
		cfgFile, configFileUsed, configFileSeen, configFileKeys = previous, used, seen, keys
		cfgMu.Unlock()
	})
}

func TestConcurrentFirstSnapshotAndGet(t *testing.T) {
	isolateProcessConfig(t)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			snap := Snapshot()
			if snap.Region != defaultRegion || snap.Domain != defaultDomain || snap.Output != "text" {
				t.Errorf("unexpected default snapshot: %+v", snap)
			}
			if idx%2 == 0 {
				got := Get()
				if got.Region != defaultRegion || got.Domain != defaultDomain {
					t.Errorf("unexpected default config: %+v", got)
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()
}

func TestConcurrentSettersPreservePublishedConfig(t *testing.T) {
	isolateProcessConfig(t)
	t.Setenv("TENCENTCLOUD_TOKEN", "env-token")
	original := Get()
	before := *original
	snap := Snapshot()
	want := Config{
		Output: "json", Region: "ap-shanghai", Domain: "example.test", CloudEndpoint: "ags.example.test",
		Auth:    AuthConfig{SecretID: "flag-id", SecretKey: "flag-key", Token: "flag-token"},
		Sandbox: SandboxConfig{DefaultUser: "sandbox-user"},
	}
	setters := map[string]func(){
		"output":         func() { SetOutput(want.Output) },
		"region":         func() { SetRegion(want.Region) },
		"domain":         func() { SetDomain(want.Domain) },
		"cloud_endpoint": func() { SetCloudEndpoint(want.CloudEndpoint) },
		"secret_id":      func() { SetSecretID(want.Auth.SecretID) },
		"secret_key":     func() { SetSecretKey(want.Auth.SecretKey) },
		"token":          func() { SetToken(want.Auth.Token) },
		"default_user":   func() { SetSandboxUser(want.Sandbox.DefaultUser) },
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, set := range setters {
		wg.Go(func() {
			<-start
			for range 32 {
				set()
			}
		})
	}
	close(start)
	for range 256 {
		if region := Get().Region; region != defaultRegion && region != want.Region {
			t.Error("unexpected region during update")
		}
		for _, token := range []string{Snapshot().Auth.Token, GetToken()} {
			if token != "env-token" && token != want.Auth.Token {
				t.Error("unexpected token during update")
			}
		}
	}
	wg.Wait()
	if *original != before || snap.Auth.Token != "env-token" {
		t.Error("setter changed an earlier Get or Snapshot result")
	}
	if *Get() != want || *Snapshot() != want {
		t.Error("concurrent setters lost an update")
	}
	for key := range setters {
		if got := GetSource(key); got != "flag" {
			t.Errorf("source for %s = %q, want flag", key, got)
		}
	}
	SetSource("token", "")
	if GetToken() != "env-token" || Snapshot().Auth.Token != "env-token" {
		t.Error("clearing the flag source did not restore environment precedence")
	}
}
