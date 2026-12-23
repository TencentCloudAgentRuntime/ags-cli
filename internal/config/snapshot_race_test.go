package config

import (
	"sync"
	"testing"
)

func TestConcurrentFirstSnapshotAndGet(t *testing.T) {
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
