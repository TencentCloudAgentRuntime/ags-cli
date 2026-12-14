package cli

import (
	"os"
	"strconv"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

var (
	previewFlag   bool
	previewEnvErr error
)

// ResolveChannel runs before commands exist. Skip global flag values using
// their registered arity. Cobra resolves command-local ambiguities later.
func ResolveChannel(args []string, getenv func(string) string) (apimeta.Channel, error) {
	var explicit, enabled bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		name, value, attached := strings.Cut(arg, "=")
		if name == "--preview" {
			explicit = true
			enabled = true
			if attached {
				var err error
				enabled, err = strconv.ParseBool(value)
				if err != nil {
					return apimeta.Stable, output.NewUsageError("INVALID_USAGE", "Invalid boolean value for --preview.", "Use --preview or --preview=false.")
				}
			}
			continue
		}
		if attached {
			continue
		}
		if arg == "-o" {
			i++
			continue
		}
		if name, ok := strings.CutPrefix(arg, "--"); ok {
			if flag := rootCmd.PersistentFlags().Lookup(name); flag != nil && flag.NoOptDefVal == "" {
				i++
			}
		}
	}
	if !explicit {
		if value := getenv("AGR_PREVIEW"); value != "" {
			var err error
			enabled, err = strconv.ParseBool(value)
			if err != nil {
				return apimeta.Stable, output.NewUsageError("INVALID_CONFIG", "Invalid boolean value for AGR_PREVIEW.", "Set AGR_PREVIEW=0 or AGR_PREVIEW=1, or pass --preview=false or --preview.")
			}
		}
	}
	if enabled {
		return apimeta.Preview, nil
	}
	return apimeta.Stable, nil
}

// SetPreviewError defers startup errors until output selection is complete.
func SetPreviewError(err error) { previewEnvErr = err }

func checkPreviewChannel() error {
	if previewEnvErr != nil {
		return previewEnvErr
	}
	enabled := previewFlag
	if !rootCmd.PersistentFlags().Changed("preview") {
		ch, err := ResolveChannel(nil, os.Getenv)
		if err != nil {
			return err
		}
		enabled = ch == apimeta.Preview
	}
	if enabled != (apimeta.ActiveChannel() == apimeta.Preview) {
		return output.NewUsageError("INVALID_USAGE", "Ambiguous --preview flag: another option consumed it as a value.", "Use --preview before the command and attach literal option values with '='.")
	}
	return nil
}
