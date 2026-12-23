package config

import (
	"sync"
	"testing"
)

func isolateProcessConfig(t *testing.T) {
	t.Helper()
	cfgMu.Lock()
	prevCfg := cfg
	prevSources := sources
	cfg = nil
	sources = nil
	cfgMu.Unlock()
	t.Cleanup(func() {
		cfgMu.Lock()
		cfg = prevCfg
		sources = prevSources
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
