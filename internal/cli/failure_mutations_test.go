package cli

import (
	"fmt"
	"strings"
	"testing"
)

func TestFailureLiteralGuardRejectsUnregisteredCode(t *testing.T) {
	const fake = "FAKE_UNDECLARED_CODE"
	const src = `package sample
 import out "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
 func helper(msg, failureCode string) error {return out.NewUsageError(failureCode,msg,"")}
 func emit(){
 const code="FAKE_"+"UNDECLARED_CODE"
 %s
 }`
	for _, body := range []string{
		`_ = out.NewUsageError("FAKE_UNDECLARED_CODE","bad","")`,
		`_ = &out.Failure{Code:code}`,
		`_ = helper("bad",code)`,
		`var failure out.Failure; failure.Code=code`,
	} {
		counts := fixtureAudit(t, map[string]string{"sample.go": fmt.Sprintf(src, body)}).counts
		if counts[fake] != 1 {
			t.Fatalf("%s: missed mutation: %v", body, counts)
		}
		if err := checkFailureLiteral(fake); err == nil || !strings.Contains(err.Error(), fake) {
			t.Fatalf("%s: expected rejection, got %v", body, err)
		}
	}
}

func TestStringConstAliasesGroupedConst(t *testing.T) {
	const source = `package sample

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"

const (
	authCode = "AUTH_FAILED"
)

var failure = output.Failure{Code: authCode}
`
	counts := fixtureAudit(t, map[string]string{"sample.go": source}).counts
	if got := counts["AUTH_FAILED"]; got != 1 {
		t.Fatalf("grouped const authCode produced %d emissions, want 1", got)
	}
}

func TestCountEmissionSitesGroupedTransitiveConst(t *testing.T) {
	const source = `package sample

import out "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"

const (
	a = "AUTH_FAILED"
	b = a
)

func emit() {
	%s
}
`
	for _, tc := range []struct {
		name  string
		body  string
		count int
	}{
		{"failure literal", `_ = out.NewCLIError(&out.Failure{Code: b})`, 1},
		{"field assignment", `var failure out.Failure; failure.Code = b`, 1},
		{"error constructor", `_ = out.NewAuthError(b, "denied", "fix")`, 1},
		{"declaration and comparison", `var failure out.Failure; _ = []string{b}; _ = failure.Code == b`, 0},
		{"shadowed alias", `const b = "OTHER"; _ = out.Failure{Code: b}`, 0},
		{"earlier alias", `const c = b; const b = "OTHER"; _ = out.Failure{Code: c}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counts := fixtureAudit(t, map[string]string{"sample.go": fmt.Sprintf(source, tc.body)}).counts
			if got := counts["AUTH_FAILED"]; got != tc.count {
				t.Fatalf("AUTH_FAILED emissions = %d, want %d", got, tc.count)
			}
		})
	}
	t.Run("cross-file package const", func(t *testing.T) {
		counts := fixtureAudit(t, map[string]string{
			"sample/codes.go": `package sample
const a = "AUTH_FAILED"
`,
			"sample/aliases.go": `package sample
const (
	b = a
	c
)
`,
			"sample/emit.go": `package sample
import out "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
func emit() {
	const earlier = c
	const c = "OTHER"
	_ = out.NewAuthError(earlier, "denied", "fix")
	_ = out.Failure{Code: c}
}
func emitLocalVariable() {
	c := "RUNTIME_CODE"
	_ = out.Failure{Code: c}
}
`,
			"elsewhere/codes.go": `package sample
const a = "WRONG_PACKAGE"
`,
		}).counts
		if counts["AUTH_FAILED"] != 1 || counts["OTHER"] != 1 || counts["RUNTIME_CODE"] != 1 || len(counts) != 3 {
			t.Fatalf("emissions = %v, want one each for AUTH_FAILED, OTHER and RUNTIME_CODE", counts)
		}
	})
}
