//go:build agr_strict_failures

package main

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"

// The integration suite builds a standalone agr, outside go test's TestMain.
func init() { cli.EnableStrictFailureCodeCheck() }
