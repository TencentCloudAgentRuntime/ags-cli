package main

import (
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
)

func TestMain(m *testing.M) {
	cli.EnableStrictFailureCodeCheck()
	m.Run()
}
