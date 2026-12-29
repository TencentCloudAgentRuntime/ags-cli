package request

import (
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// InputSource defaults to CLI behavior. Only readers that interpret a value
// as a local reference should call Check, never forwarded argv or file data.
type InputSource uint8

const (
	CLI InputSource = iota
	InlineOnly
)

func (s InputSource) Check(value string) error {
	if value == "-" || strings.HasPrefix(value, "@") {
		return s.RequireLocal()
	}
	return nil
}

// RequireLocal guards explicit paths and stdin-only options.
func (s InputSource) RequireLocal() error {
	if s != CLI {
		return output.NewError(failure.InvalidRequestInput, "local files and stdin are disabled", "Supply an inline value.")
	}
	return nil
}

func (s InputSource) ReadFlagFrom(value string, stdin io.Reader) ([]byte, error) {
	if err := s.Check(value); err != nil {
		return nil, err
	}
	return ReadFlagFrom(value, stdin)
}
func (s InputSource) ParseJSONFlagValue(name, value string, stdin io.Reader, target any) error {
	if err := s.Check(value); err != nil {
		return err
	}
	return ParseJSONFlagValue(name, value, stdin, target)
}
