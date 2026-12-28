package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestJQExactNumbers(t *testing.T) {
	const data = `{"nested":[9007199254740993,9223372036854775807,-9223372036854775808,18446744073709551615,1.25,5e-1]}`
	for _, tc := range []struct{ expr, want string }{
		{".nested", "[9007199254740993,9223372036854775807,-9223372036854775808,18446744073709551615,1.25,0.5]"},
		{".nested[0] > 9007199254740992", "true"},
		{".nested[1] + 1", "9223372036854775808"},
		{".nested[2] - 1", "-9223372036854775809"},
		{".nested[3] + 1", "18446744073709551616"},
		{".nested[3] == 18446744073709551615", "true"},
		{".nested[4] + .nested[5]", "1.75"},
	} {
		var buf bytes.Buffer
		if err := applyJQ(&buf, []byte(data), tc.expr, false); err != nil || buf.String() != tc.want+"\n" {
			t.Errorf("%s: got %q, %v, want %s", tc.expr, buf.String(), err, tc.want)
		}
	}
}

func TestRenderEnvelopeJQEvalErrorProtection(t *testing.T) {
	const secret = "jq-eval-leak-credential"
	env := &Envelope{Data: map[string]any{"Token": secret}}
	expr := `.Data.Token | tonumber`
	var protected, plain bytes.Buffer
	errProtected := RenderEnvelopeWithProtection(&protected, env, expr, true)
	errPlain := RenderEnvelopeWithProtection(&plain, env, expr, false)
	if errProtected == nil || !strings.Contains(errProtected.Error(), "[REDACTED] to protect credentials") {
		t.Fatalf("protected: %v", errProtected)
	}
	if errPlain == nil || strings.Contains(errPlain.Error(), "[REDACTED]") {
		t.Fatalf("plain should surface jq error: %v", errPlain)
	}
	payload, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var unprotected bytes.Buffer
	if err := applyJQ(&unprotected, payload, expr, false); err == nil || strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("applyJQ unprotected: %v", err)
	}
}
