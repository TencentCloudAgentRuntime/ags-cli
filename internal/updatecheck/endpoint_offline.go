//go:build agr_update_test

package updatecheck

import (
	"cmp"
	"os"
)

// Offline CLI tests serve VERSION from a loopback HTTP server.
func versionURL() string {
	return cmp.Or(os.Getenv("_TEST_VERSION_URL"), VersionURL)
}
