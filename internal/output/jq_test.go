package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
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
		compiled, err := CompileJQ(tc.expr)
		if err != nil {
			t.Fatal(err)
		}
		if err := compiled.apply(&buf, []byte(data), false); err != nil || buf.String() != tc.want+"\n" {
			t.Errorf("%s: got %q, %v, want %s", tc.expr, buf.String(), err, tc.want)
		}
	}
}

func TestRenderEnvelopeChecksFailureBeforeJQCompile(t *testing.T) {
	for _, expr := range []string{"invalid[", "unknown_filter"} {
		t.Run(expr, func(t *testing.T) {
			old := FailureCheckForTest
			t.Cleanup(func() { FailureCheckForTest = old })
			env := NewFailedEnvelope("probe", &Failure{Code: "INTERNAL_ERROR"}, "cloud", 0)
			checks := 0
			FailureCheckForTest = func(id string, failure *Failure) {
				if id != env.Command || failure != env.Failure {
					t.Fatalf("unexpected failure check: %q, %v", id, failure)
				}
				checks++
			}
			err := RenderEnvelopeWithProtection(io.Discard, env, expr, false)
			var jqErr *JQError
			if !errors.As(err, &jqErr) || jqErr.Phase != JQPhaseCompile || checks != 1 {
				t.Fatalf("got %d failure checks and %v, want one check and a compile error", checks, err)
			}
		})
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
	compiled, err := CompileJQ(expr)
	if err != nil {
		t.Fatal(err)
	}
	if err := compiled.apply(&unprotected, payload, false); err == nil || strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("applyJQ unprotected: %v", err)
	}
}

func TestJQResultEncodingErrors(t *testing.T) {
	for _, expr := range []string{"nan", "(-1 | sqrt)", "1, nan", "{a: nan}"} {
		for _, protect := range []bool{false, true} {
			var buf bytes.Buffer
			err := RenderEnvelopeWithProtection(&buf, &Envelope{}, expr, protect)
			var jqErr *JQError
			var encodeErr *json.UnsupportedValueError
			want := "--jq evaluation error: output encoding error: json: unsupported value: NaN"
			if protect {
				want = "--jq evaluation error: details [REDACTED] to protect credentials"
			}
			if !errors.As(err, &jqErr) || jqErr.Phase != JQPhaseEval || err.Error() != want ||
				errors.As(err, &encodeErr) != !protect || buf.Len() != 0 {
				t.Errorf("%q protected=%t: err=%v cause=%v stdout=%q", expr, protect, err, encodeErr, &buf)
			}
		}
	}
}

func TestEnvelopeRenderErrorTypes(t *testing.T) {
	for _, tc := range []struct {
		expr  string
		phase JQErrorPhase
	}{
		{"invalid[", JQPhaseCompile},
		{"unknown_filter", JQPhaseCompile},
		{`error("test")`, JQPhaseEval},
	} {
		err := RenderEnvelope(io.Discard, &Envelope{}, tc.expr)
		var jqErr *JQError
		if !errors.As(err, &jqErr) || jqErr.Phase != tc.phase || !errors.Is(err, jqErr.Err) {
			t.Errorf("%s: got %v, want %s error with cause", tc.expr, err, tc.phase)
		}
	}

	reader, writer := io.Pipe()
	_ = reader.Close()
	defer func() { _ = writer.Close() }()
	for _, expr := range []string{"", ".Data"} {
		err := RenderEnvelope(writer, &Envelope{}, expr)
		var writeErr *OutputWriteError
		if !errors.As(err, &writeErr) || !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("%q: write error = %v", expr, err)
		}
		err = RenderEnvelope(writer, &Envelope{Data: make(chan int)}, expr)
		var encodeErr *json.UnsupportedTypeError
		if !errors.As(err, &encodeErr) || errors.As(err, &writeErr) {
			t.Errorf("%q: encode error = %v", expr, err)
		}
	}
}
