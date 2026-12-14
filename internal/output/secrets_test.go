package output

import (
	"context"
	"slices"
	"sync"
	"testing"
)

func TestSecretScope(t *testing.T) {
	const global, local = "test-process-credential", "test-request-credential"
	MaskSecretContext(t.Context(), global)
	a, b := WithSecretScope(t.Context()), WithSecretScope(t.Context())
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			MaskSecretContext(context.WithoutCancel(a), local)
			MaskSecretContext(a, global)
			got := RuntimeSecretsContext(a)
			if !slices.Contains(got, local) || !slices.Contains(got, global) || len(got) != len(RuntimeSecrets())+1 {
				t.Error("request credentials missing or duplicated")
			}
			if slices.Contains(RuntimeSecretsContext(b), local) || slices.Contains(RuntimeSecrets(), local) {
				t.Error("request credential escaped its scope")
			}
		})
	}
	wg.Wait()
}
