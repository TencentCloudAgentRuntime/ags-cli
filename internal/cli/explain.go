package cli

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/clouderror"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/spf13/cobra"
)

// ExplainData is the machine-readable explanation for one AGR error or exit
// code.
type ExplainData struct {
	Code string `json:"Code"`
	Kind string `json:"Kind"`
	// ExitCode is the default when a failure can return a variable process status.
	ExitCode         int      `json:"ExitCode"`
	ExitCodeVaries   bool     `json:"ExitCodeVaries,omitempty"`
	Retryable        bool     `json:"Retryable"`
	Meaning          string   `json:"Meaning"`
	AffectedCommands []string `json:"AffectedCommands"`
	Fix              []string `json:"Fix"`
	Related          []string `json:"Related"`
}

var explainCmd = &cobra.Command{
	Use:     "explain <CODE|exit-codes>",
	Short:   "Explain an AGR error code or exit codes",
	Example: exampleBlocks("agr explain MISSING_CLOUD_CREDENTIALS", "agr explain exit-codes"),
	Args:    requireOnePositional("code", "Run: agr explain <CODE> or agr explain exit-codes."),
}

func init() {
	explainCmd.RunE = Wrap("explain", explainFn)
	rootCmd.AddCommand(explainCmd)
	registerBuiltinSchemaDef(command.Def{
		Spec: command.Spec{
			ID:                  "explain",
			SkipConfigPreflight: true,
			Path:                []string{"explain"},
			Use:                 "explain <CODE|exit-codes>",
			Short:               "Explain an AGR error code or exit codes",
			Args:                []command.ArgSpec{{Name: "code", Required: true}},
			SupportsJSON:        true,
		},
		Source: command.SourceBuiltin,
	})
}

func explainFn(cmd *cobra.Command, args []string) (*CmdResult, error) {
	code := strings.TrimSpace(args[0])
	if strings.EqualFold(code, "exit-codes") {
		data := exitCodeTable()
		return OK(data, func(w io.Writer) {
			fmt.Fprintln(w, "0   success")
			fmt.Fprintln(w, "1   error")
			fmt.Fprintln(w, "2   usage")
			fmt.Fprintln(w, "4   auth")
			fmt.Fprintln(w, "255 remote_execution_failed")
		}), nil
	}
	data := explainCodeData(code)
	return OK(data, func(w io.Writer) {
		exit := strconv.Itoa(data.ExitCode)
		if data.ExitCodeVaries {
			exit = "varies (" + exit + " default)"
		}
		fmt.Fprintf(w, "%s (kind: %s, exit: %s, retryable: %s)\n\n", data.Code, data.Kind, exit, yesNo(data.Retryable))
		fmt.Fprintln(w, "Meaning:")
		fmt.Fprintf(w, "  %s\n\n", data.Meaning)
		fmt.Fprintln(w, "Affected commands:")
		affected := strings.Join(data.AffectedCommands, ", ")
		if len(data.AffectedCommands) == 0 {
			affected = "(none)"
		}
		fmt.Fprintf(w, "  %s\n\n", affected)
		fmt.Fprintln(w, "Fix:")
		for _, f := range data.Fix {
			fmt.Fprintf(w, "  %s\n", f)
		}
	}), nil
}

func exitCodeTable() map[string]string {
	return map[string]string{"0": "success", "1": "error", "2": "usage", "4": "auth", "255": "remote_execution_failed"}
}

func normalizeExplainCode(code string) string {
	switch code {
	case "0":
		return "SUCCESS"
	case "1":
		return "ERROR"
	case "2":
		return "USAGE"
	case "4":
		return "AUTH"
	case "255":
		return "REMOTE_EXECUTION_FAILED"
	default:
		return code
	}
}

// CLI codes and exit aliases take precedence over public Cloud API codes.
// Only the CLI registry uses uppercase identifiers for display.
func explainCodeData(code string) ExplainData {
	upper := strings.ToUpper(code)
	key := normalizeExplainCode(upper)
	base := ExplainData{Code: upper}
	if def, ok := errorDefinitions[key]; ok {
		base.Related = []string{"agr doctor"}
		base.Kind, base.ExitCode, base.ExitCodeVaries = def.Kind, def.ExitCode, def.ExitCodeVaries
		base.Retryable, base.Meaning, base.Fix = def.Retryable, def.Meaning, slices.Clone(def.Fix)
		if def.Related != nil {
			base.Related = slices.Clone(def.Related)
		}
		base.AffectedCommands = def.Scope.commands(key)
		return base
	}
	switch {
	case strings.HasPrefix(upper, "DATA_PLANE_"):
		base.Related = []string{"agr doctor"}
		base.Kind = output.KindGenericError
		base.ExitCode = output.ExitGenericError
		base.Meaning = "The data-plane PTY session failed inside the sandbox. The suffix is the observed connect error code."
		base.AffectedCommands = affectedCommands("DATA_PLANE_SESSION_ERROR")
		base.Fix = []string{"Rerun with --debug and share stderr diagnostics if it persists.", "Verify the instance is RUNNING and the requested user exists."}
	case upper == "CLIENTERROR.NETWORKERROR":
		base.Code = "ClientError.NetworkError"
		base.Related = []string{"agr doctor"}
		base.Kind = output.KindNetwork
		base.ExitCode = output.ExitNetwork
		base.Meaning = "The CLI received no Tencent Cloud API response, for example because DNS failed, the connection was refused or the request timed out. Failure.Details includes Stage=http_request, Operation and Endpoint when available."
		base.AffectedCommands = []string{}
		base.Fix = []string{"Check network connectivity, proxy settings and cloud_endpoint (AGR_CLOUD_ENDPOINT).", "agr doctor", "The request may have reached the service; check the operation's outcome before retrying."}
	default:
		entry := clouderror.Lookup(code)
		base = ExplainData{
			Code: entry.Code, Kind: entry.Kind, ExitCode: entry.ExitCode, Retryable: entry.Retryable,
			Meaning: entry.Meaning, Fix: entry.Fix, Related: entry.Related, AffectedCommands: []string{},
		}
		switch {
		case entry.Code == "AuthFailure.Registry" || entry.Code == "AuthFailure.CLSPushLog" || entry.Code == "ResourceNotFound.StorageMount":
			base.AffectedCommands = []string{"tool.create", "tool.update", "instance.create"}
		case entry.Code == "ResourceInsufficient.SubnetIP" || entry.Code == "LimitExceeded.CPU" || entry.Code == "LimitExceeded.Memory" || entry.Code == "LimitExceeded.SandboxInstance":
			base.AffectedCommands = []string{"instance.create", "instance.resume"}
		case entry.Kind == output.KindRateLimit || entry.Kind == output.KindAuthOrPermission:
			base.AffectedCommands = affectedCommands("AUTH_FAILED")
		case entry.Code == "ResourceNotFound.SandboxTool":
			base.AffectedCommands = []string{"tool.get", "tool.delete", "tool.update", "instance.create"}
		case entry.Code == "ResourceNotFound.SandboxInstance":
			base.AffectedCommands = affectedCommands("INSTANCE_NOT_FOUND")
		}
	}
	return base
}

func (scope commandScope) commands(code string) []string {
	switch scope {
	case allCommands:
		return slices.Clone(buildSchemaCatalog(rootCmd).allCommands)
	case startupConfigCommands:
		ids := affectedCommands(code)
		for _, id := range buildSchemaCatalog(rootCmd).allCommands {
			if !channelIndependent(id) {
				ids = append(ids, id)
			}
		}
		return uniqueSorted(ids)
	case authenticatedCommands:
		return affectedCommands("AUTH_FAILED")
	case remoteCommands:
		return uniqueSorted(append(affectedCommands("REMOTE_CODE_FAILED"), affectedCommands("REMOTE_COMMAND_FAILED")...))
	case tunnelParent:
		return []string{"instance.mobile.connect"}
	case tunnelCommands:
		// The hidden child reports these to its public parent.
		return []string{"instance.mobile.tunnel", "instance.mobile.connect"}
	case withoutJSON:
		return uniqueSorted(append(commandsWithoutJSONOutput(), affectedCommands(code)...))
	case declaredArray:
		return append([]string{}, affectedCommands(code)...)
	default:
		return affectedCommands(code)
	}
}

func affectedCommands(code string) []string {
	return slices.Clone(buildSchemaCatalog(rootCmd).byFailure[code])
}

func commandsWithoutJSONOutput() []string {
	return slices.Clone(buildSchemaCatalog(rootCmd).withoutJSON)
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func uniqueSorted(values []string) []string {
	slices.Sort(values)
	return slices.Compact(values)
}
