package sandbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

func TestConnectorMemoryTokens(t *testing.T) {
	cfg := config.Resolve(&config.Config{Auth: config.AuthConfig{SecretID: "id", SecretKey: "key"}})
	source := NewMemoryTokens(t.Context())
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	raw := func(ctx context.Context, action, endpoint string, payload []byte) ([]byte, error) {
		if action != "AcquireSandboxInstanceToken" {
			return nil, fmt.Errorf("unexpected %s", action)
		}
		n := calls.Add(1)
		if n == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return fmt.Appendf(nil, `{"Response":{"Token":"sandbox-secret-%d"}}`, n), nil
	}
	run := func(ctx context.Context, c *config.Config, id string) error {
		scope := &redact.SecretScope{}
		defer scope.Close()
		connector := Connector{SDK: &controlplane.SDK{Config: c, RawSender: raw, RedactScope: scope}, TokenSource: source}
		if _, err := connector.Connect(ctx, id); err != nil {
			return err
		}
		if text := redact.New(scope).RedactString(source.lookup(Key(c, id))); strings.Contains(text, "secret") {
			return errors.New("cached token not registered")
		}
		return nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- run(ctx, cfg, "ins") }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("never acquired")
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if err := run(t.Context(), cfg, "ins"); err != nil {
				t.Error(err)
			}
		})
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled waiter stuck")
	}
	close(release)
	wg.Wait()
	if err := run(t.Context(), cfg, "ins"); err != nil || calls.Load() != 1 {
		t.Fatalf("hit: %v calls=%d", err, calls.Load())
	}
	k := Key(cfg, "ins")
	source.Invalidate(k, "sandbox-secret-1")
	if err := run(t.Context(), cfg, "ins"); err != nil {
		t.Fatal(err)
	}
	source.Invalidate(k, "sandbox-secret-1")
	if err := run(t.Context(), cfg, "ins"); err != nil || calls.Load() != 2 || source.lookup(k) != "sandbox-secret-2" {
		t.Fatal("late 401 evicted refreshed token")
	}
	for _, change := range []func(*config.Config){
		func(c *config.Config) { c.Auth.SecretID = "other" },
		func(c *config.Config) { c.Auth.SecretKey = "rotated" },
		func(c *config.Config) { c.Auth.Token = "temporary" },
		func(c *config.Config) { c.CloudEndpoint = "another.test" },
		func(c *config.Config) { c.Region = "ap-shanghai" },
		func(c *config.Config) { c.Domain = "other.test" },
	} {
		other := *cfg
		change(&other)
		if err := run(t.Context(), &other, "ins"); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(t.Context(), cfg, "other"); err != nil || calls.Load() != 9 {
		t.Errorf("isolation: %v calls=%d", err, calls.Load())
	}
}

func TestMemoryTokensCapacity(t *testing.T) {
	s := NewMemoryTokens(t.Context())
	for i := range 1025 {
		k := TokenKey{Instance: fmt.Sprint(i)}
		_, err := s.Token(t.Context(), k, func(context.Context) (string, error) { return k.Instance, nil })
		if err != nil || s.lookup(k) != k.Instance || len(s.tokens) != min(i+1, 1024) {
			t.Fatalf("entry %d: len=%d, err=%v", i, len(s.tokens), err)
		}
	}
}

func TestMemoryTokensAllWaitersCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewMemoryTokens(t.Context())
		k := TokenKey{Instance: "ins-1"}
		wait, cancel := context.WithCancel(t.Context())
		release := make(chan struct{})
		var calls atomic.Int32
		acquire := func(ctx context.Context) (string, error) {
			calls.Add(1)
			select {
			case <-release:
				return "shared", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		done := make(chan error, 2)
		for range 2 {
			go func() { _, err := s.Token(wait, k, acquire); done <- err }()
		}
		synctest.Wait()
		cancel()
		for range 2 {
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		}
		close(release)
		synctest.Wait()
		if s.lookup(k) != "shared" || calls.Load() != 1 {
			t.Fatalf("refresh did not outlive all waiters: calls=%d", calls.Load())
		}
	})
}

func TestKeyDefaults(t *testing.T) {
	if Key(nil, "ins") != Key(config.Snapshot(), "ins") {
		t.Fatal("nil config did not use snapshot")
	}
	cfg := &config.Config{}
	k := Key(cfg, "ins")
	if k != Key(config.Resolve(cfg), "ins") || len(k.Account) != 64 {
		t.Fatal("unexpected default key")
	}
	source := NewMemoryTokens(t.Context())
	source.tokens[k] = "cached"
	c := Connector{TokenSource: source}
	got, err := c.memoryToken(t.Context(), &controlplane.SDK{Config: cfg}, "ins")
	if err != nil || got != "cached" {
		t.Fatalf("lookup: %q %v", got, err)
	}
	source.Invalidate(Key(cfg, "ins"), got)
	if source.lookup(k) != "" {
		t.Fatal("401 did not invalidate cached token")
	}
}
