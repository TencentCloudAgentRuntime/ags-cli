package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"strconv"
	"strings"

	"github.com/itchyny/gojq"
)

// RenderEnvelope writes an Envelope to w as JSON. If jqExpr is non-empty,
// the expression is applied and only the filtered result is written.
func RenderEnvelope(w io.Writer, env *Envelope, jqExpr string) error {
	return RenderEnvelopeWithProtection(w, env, jqExpr, false)
}

// RenderEnvelopeWithProtection writes env like RenderEnvelope. When
// protectEvalErrors is true, gojq evaluation errors are redacted instead of
// echoing values that may contain credentials.
func RenderEnvelopeWithProtection(w io.Writer, env *Envelope, jqExpr string, protectEvalErrors bool) error {
	FinalizeEnvelope(env)
	encoder := json.NewEncoder(w)

	if jqExpr == "" {
		return encoder.Encode(env)
	}

	data, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("failed to marshal envelope: %w", err)
	}

	return applyJQ(w, data, jqExpr, protectEvalErrors)
}

func applyJQ(w io.Writer, data []byte, expr string, protectEvalErrors bool) error {
	query, err := gojq.Parse(expr)
	if err != nil {
		return fmt.Errorf("invalid --jq expression: %w", err)
	}

	code, err := gojq.Compile(query)
	if err != nil {
		return fmt.Errorf("invalid --jq expression: %w", err)
	}

	var input any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&input); err != nil {
		return fmt.Errorf("failed to parse JSON for --jq: %w", err)
	}

	iter := code.Run(normalizeJQNumbers(input))
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)

	for {
		v, ok := iter.Next()
		if !ok {
			break
		}
		if e, isErr := v.(error); isErr {
			// After acquiring credentials the CLI cannot safely echo gojq
			// errors. Filters can transform values and gojq truncates them
			// before the diagnostic redactor sees them.
			if protectEvalErrors {
				return errors.New("--jq evaluation error: details [REDACTED] to protect credentials")
			}
			return fmt.Errorf("--jq evaluation error: %w", e)
		}
		if s, isStr := v.(string); isStr {
			fmt.Fprintln(&buf, s)
		} else {
			if err := encoder.Encode(v); err != nil {
				return fmt.Errorf("--jq output encoding error: %w", err)
			}
		}
	}
	if _, err := w.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("--jq output write error: %w", err)
	}
	return nil
}

// RenderEnvelopeToStdout is a convenience for error paths (e.g. root.go)
// that need to write a failed envelope without going through Wrap.
func RenderEnvelopeToStdout(env *Envelope) error {
	return RenderEnvelope(os.Stdout, env, "")
}

// Normalize the decoded tree in place. Keep integers exact even on 32-bit hosts.
func normalizeJQNumbers(value any) any {
	switch v := value.(type) {
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			f, _ := v.Float64()
			return f
		}
		if i, err := strconv.Atoi(v.String()); err == nil {
			return i
		}
		n, _ := new(big.Int).SetString(v.String(), 10)
		return n
	case []any:
		for i, item := range v {
			v[i] = normalizeJQNumbers(item)
		}
	case map[string]any:
		for k, item := range v {
			v[k] = normalizeJQNumbers(item)
		}
	}
	return value
}
