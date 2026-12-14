// Package sandbox connects to an existing instance using only data-plane clients.
package sandbox

import (
	"fmt"

	"github.com/TencentCloudAgentRuntime/ags-go-sdk/connection"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/constant"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/code"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/command"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/filesystem"
)

// Host returns the port-specific data-plane hostname.
func Host(instanceID, domain string, port int) string {
	return fmt.Sprintf("%d-%s.%s", port, instanceID, domain)
}

// Clients groups the services available through one instance token.
type Clients struct {
	Files    *filesystem.Client
	Commands *command.Client
	Code     *code.Client
}

// New prepares data-plane clients without contacting the control plane.
func New(instanceID, domain, accessToken string) (*Clients, error) {
	config := func(port int) *connection.Config {
		return &connection.Config{Domain: Host(instanceID, domain, port), AccessToken: accessToken}
	}
	files, err := filesystem.New(config(constant.EnvdPort))
	if err != nil {
		return nil, fmt.Errorf("failed to initialize filesystem client: %w", err)
	}
	commands, err := command.New(config(constant.EnvdPort))
	if err != nil {
		return nil, fmt.Errorf("failed to initialize command client: %w", err)
	}
	return &Clients{Files: files, Commands: commands, Code: code.New(config(constant.CodePort))}, nil
}
