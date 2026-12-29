package proxy

import (
	"fmt"
	"net"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func ValidateListenAddress(address string) error {
	if address == "localhost" {
		return nil
	}
	if net.ParseIP(address) == nil {
		return output.NewError(failure.InvalidAddress, fmt.Sprintf("invalid address %q: must be a valid IP address or \"localhost\"", address), "Use localhost, 127.0.0.1, ::1, or another valid IP address.")
	}
	return nil
}
