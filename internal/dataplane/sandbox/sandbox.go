// Package sandbox connects to an existing instance using only data-plane clients.
package sandbox

import (
	"context"
	"fmt"
	"io"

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

type Files interface {
	Read(context.Context, string, *filesystem.ReadConfig) (io.Reader, error)
	Write(context.Context, string, io.Reader, *filesystem.WriteConfig) (*filesystem.WriteInfo, error)
}

type Commands interface {
	Start(context.Context, string, *command.ProcessConfig, *command.OnOutputConfig) (*command.Handle, error)
	Run(context.Context, string, *command.ProcessConfig, *command.OnOutputConfig) (*command.Result, error)
}

type Code interface {
	RunCode(context.Context, string, *code.RunCodeConfig, *code.OnOutputConfig) (*code.Execution, error)
}

// ResolveUser returns the effective sandbox user.
// Priority: flag value > config default_user > "user".
func ResolveUser(flagValue, defaultUser string) string {
	if flagValue != "" {
		return flagValue
	}
	if defaultUser != "" {
		return defaultUser
	}
	return "user"
}

// Clients groups the services available through one instance token.
type Clients struct {
	Files    Files
	Commands Commands
	Code     Code
	// RunSh is optional for clients that only implement SDK commands.
	RunSh func(context.Context, string, *command.ProcessConfig, *command.OnOutputConfig) (*command.Result, error)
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
	envd := config(constant.EnvdPort)
	commands, err := command.New(envd)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize command client: %w", err)
	}
	sh := shRunner{baseURL: "https://" + envd.Domain, token: envd.AccessToken}
	return &Clients{Files: files, Commands: commands, Code: code.New(config(constant.CodePort)), RunSh: sh.run}, nil
}
