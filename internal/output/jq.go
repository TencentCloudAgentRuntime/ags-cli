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

// JQErrorPhase identifies which part of a filter failed.
type JQErrorPhase string

const (
	JQPhaseCompile JQErrorPhase = "compile"
	JQPhaseEval    JQErrorPhase = "eval"
)

// JQError reports a filter failure, including results that cannot be encoded as JSON.
type JQError struct {
	Phase     JQErrorPhase
	Err       error
	Protected bool // The original cause was replaced with a fixed, safe diagnostic.
}

func (e *JQError) Error() string {
	if e.Phase == JQPhaseCompile {
		return "invalid --jq expression: " + e.Err.Error()
	}
	return "--jq evaluation error: " + e.Err.Error()
}

func (e *JQError) Unwrap() error { return e.Err }

func jqEvalError(err error, protect bool) *JQError {
	// Filters can transform credentials and gojq can truncate them before
	// the diagnostic redactor sees them. Discard the original cause too.
	if protect {
		err = errors.New("details [REDACTED] to protect credentials")
	}
	return &JQError{Phase: JQPhaseEval, Err: err, Protected: protect}
}

// OutputWriteError identifies an error returned by the destination writer.
type OutputWriteError struct{ Err error }

func (e *OutputWriteError) Error() string { return e.Err.Error() }
func (e *OutputWriteError) Unwrap() error { return e.Err }

// CompiledJQ holds a parsed and compiled filter ready for evaluation.
type CompiledJQ struct{ code *gojq.Code }

// CompileJQ returns nil for an empty expression (unfiltered output).
func CompileJQ(expr string) (*CompiledJQ, error) {
	if expr == "" {
		return nil, nil
	}
	query, err := gojq.Parse(expr)
	if err != nil {
		return nil, &JQError{Phase: JQPhaseCompile, Err: err}
	}
	code, err := gojq.Compile(query)
	if err != nil {
		return nil, &JQError{Phase: JQPhaseCompile, Err: err}
	}
	return &CompiledJQ{code: code}, nil
}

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
	compiled, err := CompileJQ(jqExpr)
	if err != nil {
		return err
	}
	return renderFinalizedEnvelope(w, env, compiled, protectEvalErrors)
}

type envelopeWriter struct {
	w   io.Writer
	err error
}

func (w *envelopeWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	w.err = err
	return n, err
}

// RenderEnvelopeCompiled writes the full envelope when compiled is nil.
func RenderEnvelopeCompiled(w io.Writer, env *Envelope, compiled *CompiledJQ, protectEvalErrors bool) error {
	FinalizeEnvelope(env)
	return renderFinalizedEnvelope(w, env, compiled, protectEvalErrors)
}

func renderFinalizedEnvelope(w io.Writer, env *Envelope, compiled *CompiledJQ, protectEvalErrors bool) error {
	if compiled == nil {
		ew := envelopeWriter{w: w}
		err := json.NewEncoder(&ew).Encode(env)
		if ew.err != nil {
			return &OutputWriteError{Err: ew.err}
		}
		return err
	}

	data, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("failed to marshal envelope: %w", err)
	}
	return compiled.apply(w, data, protectEvalErrors)
}

func (compiled *CompiledJQ) apply(w io.Writer, data []byte, protectEvalErrors bool) error {
	var input any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&input); err != nil {
		return fmt.Errorf("failed to parse JSON for --jq: %w", err)
	}

	iter := compiled.code.Run(normalizeJQNumbers(input))
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)

	for {
		v, ok := iter.Next()
		if !ok {
			break
		}
		if e, isErr := v.(error); isErr {
			return jqEvalError(e, protectEvalErrors)
		}
		if s, isStr := v.(string); isStr {
			fmt.Fprintln(&buf, s)
		} else if err := encoder.Encode(v); err != nil {
			return jqEvalError(fmt.Errorf("output encoding error: %w", err), protectEvalErrors)
		}
	}
	if _, err := w.Write(buf.Bytes()); err != nil {
		return &OutputWriteError{Err: err}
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
