package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"os"
	"strconv"
	"strings"

	"github.com/itchyny/gojq"
)

// ValidateJQ checks syntax and resolves functions before a command can have side effects.
func ValidateJQ(expr string) error {
	if expr == "" {
		return nil
	}
	q, err := gojq.Parse(expr)
	if err == nil {
		_, err = gojq.Compile(q)
	}
	if err != nil {
		return fmt.Errorf("invalid --jq expression: %w", err)
	}
	return nil
}

// RenderEnvelope writes an Envelope to w as JSON. If jqExpr is non-empty,
// the expression is applied and only the filtered result is written.
func RenderEnvelope(w io.Writer, env *Envelope, jqExpr string) error {
	env.markPreview()
	CheckFailure(env.Command, env.Failure)
	encoder := json.NewEncoder(w)

	if jqExpr == "" {
		return encoder.Encode(env)
	}

	data, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("failed to marshal envelope: %w", err)
	}

	return applyJQ(w, data, jqExpr)
}

func applyJQ(w io.Writer, data []byte, expr string) error {
	query, err := gojq.Parse(expr)
	if err != nil {
		return fmt.Errorf("invalid --jq expression: %w", err)
	}

	var input any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&input); err != nil {
		return fmt.Errorf("failed to parse JSON for --jq: %w", err)
	}

	iter := query.Run(normalizeJQNumbers(input))
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)

	for {
		v, ok := iter.Next()
		if !ok {
			break
		}
		if e, isErr := v.(error); isErr {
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
