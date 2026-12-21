package sandbox

import "testing"

func TestHost(t *testing.T) {
	const want = "49983-ins-unit.ap-guangzhou.tencentags.com"
	if got := Host("ins-unit", "ap-guangzhou.tencentags.com", 49983); got != want {
		t.Fatalf("Host() = %q, want %q", got, want)
	}
}
