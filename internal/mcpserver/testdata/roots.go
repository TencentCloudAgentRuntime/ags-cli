// This file is overlaid into cmd/agr only for the stdio test binary.
// Go 1.25 on macOS ignores SSL_CERT_FILE when loading platform roots.
package main

import (
	"crypto/x509"
	"os"
)

func init() {
	pem, err := os.ReadFile(os.Getenv("AGR_TEST_CA_FILE"))
	if err != nil {
		panic(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		panic("invalid mock proxy certificate")
	}
	x509.SetFallbackRoots(roots)
}
