package instance

import (
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
)

func TestTransferReadCumulative(t *testing.T) {
	var counts []int64
	ctx := observe.WithObserver(t.Context(), func(e observe.Event) {
		if e.Phase == observe.TransferRead {
			counts = append(counts, e.Count)
		}
	})
	r := progressReader{ctx: ctx, Reader: strings.NewReader("1234567")}
	for range 3 {
		if _, err := r.Read(make([]byte, 3)); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(counts, []int64{3, 6, 7}) {
		t.Fatalf("bytes read: %v", counts)
	}
}
