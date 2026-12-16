package cli

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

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
			ID:           "explain",
			Path:         []string{"explain"},
			Use:          "explain <CODE|exit-codes>",
			Short:        "Explain an AGR error code or exit codes",
			Args:         []command.ArgSpec{{Name: "code", Required: true}},
			SupportsJSON: true,
		},
		Source: command.SourceBuiltin,
	})
}

func explainFn(cmd *cobra.Command, args []string) (*CmdResult, error) {
	code := strings.ToUpper(args[0])
	if strings.EqualFold(args[0], "exit-codes") {
		data := exitCodeTable()
		return OK(data, func(w io.Writer) {
			fmt.Fprintln(w, "0   success")
			fmt.Fprintln(w, "1   error")
			fmt.Fprintln(w, "2   usage")
			fmt.Fprintln(w, "4   auth")
			fmt.Fprintln(w, "255 remote_execution_failed")
		}), nil
	}
	lookupCode := normalizeExplainCode(code)
	data, _ := explainCodeData(lookupCode)
	data.Code = code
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
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "0", "SUCCESS":
		return "SUCCESS"
	case "1", "ERROR":
		return "ERROR"
	case "2", "USAGE":
		return "USAGE"
	case "4", "AUTH":
		return "AUTH"
	case "255", "REMOTE_EXECUTION_FAILED":
		return "REMOTE_EXECUTION_FAILED"
	default:
		return strings.ToUpper(strings.TrimSpace(code))
	}
}

// The registry contains exact AGR codes. Only unmatched codes use the
// ordered prefix rules below for SDK and legacy data-plane diagnostics.
func explainCodeData(code string) (ExplainData, bool) {
	base := ExplainData{Code: code, Related: []string{"agr doctor"}}
	if def, ok := errorDefinitions[code]; ok {
		base.Kind, base.ExitCode, base.ExitCodeVaries = def.Kind, def.ExitCode, def.ExitCodeVaries
		base.Retryable, base.Meaning, base.Fix = def.Retryable, def.Meaning, slices.Clone(def.Fix)
		if def.Related != nil {
			base.Related = slices.Clone(def.Related)
		}
		base.AffectedCommands = def.Scope.commands(code)
		return base, true
	}
	// Prefix-match common Tencent Cloud SDK error code families
	switch {
	case strings.HasPrefix(code, "DATA_PLANE_"):
		base.Kind = output.KindGenericError
		base.ExitCode = output.ExitGenericError
		base.Meaning = "The data-plane PTY session failed inside the sandbox. The suffix is the observed connect error code."
		base.AffectedCommands = affectedCommands("DATA_PLANE_SESSION_ERROR")
		base.Fix = []string{"Rerun with --debug and share stderr diagnostics if it persists.", "Verify the instance is RUNNING and the requested user exists."}
	case strings.HasPrefix(code, "AUTHFAILURE") || strings.HasPrefix(code, "UNAUTHORIZEDOPERATION"):
		base.Kind = output.KindAuthOrPermission
		base.ExitCode = output.ExitAuthOrPermission
		base.Meaning = "Authentication or authorization failed at the Tencent Cloud API level."
		base.AffectedCommands = affectedCommands("AUTH_FAILED")
		base.Fix = []string{"Check your credentials (TENCENTCLOUD_SECRET_ID/TENCENTCLOUD_SECRET_KEY).", "Verify your account has AGS permissions.", "agr doctor"}
	case strings.HasPrefix(code, "RESOURCENOTFOUND.SANDBOXTOOL"):
		base.Kind = output.KindNotFound
		base.ExitCode = output.ExitGenericError
		base.Meaning = "The requested sandbox tool was not found on the server."
		base.AffectedCommands = []string{"tool.get", "tool.delete", "tool.update", "instance.create"}
		base.Fix = []string{"agr tool list", "Verify the tool ID is correct and the tool has not been deleted."}
	case strings.HasPrefix(code, "RESOURCENOTFOUND.SANDBOXINSTANCE"):
		base.Kind = output.KindNotFound
		base.ExitCode = output.ExitGenericError
		base.Meaning = "The requested sandbox instance was not found on the server."
		base.AffectedCommands = affectedCommands("INSTANCE_NOT_FOUND")
		base.Fix = []string{"agr instance list", "Verify the instance ID is correct and the instance has not been deleted."}
	case strings.HasPrefix(code, "RESOURCENOTFOUND"):
		base.Kind = output.KindNotFound
		base.ExitCode = output.ExitGenericError
		base.Meaning = "The requested resource was not found on the server."
		base.AffectedCommands = []string{}
		base.Fix = []string{"Verify the resource ID is correct and the resource has not been deleted.", "Use the matching list command for that resource type."}
	case strings.HasPrefix(code, "LIMITEXCEEDED") || code == "REQUESTLIMITEXCEEDED" || strings.HasPrefix(code, "RESOURCEINSUFFICIENT"):
		base.Kind = output.KindRateLimit
		base.ExitCode = output.ExitGenericError
		base.Retryable = true
		base.Meaning = "A rate limit or resource quota has been exceeded."
		base.AffectedCommands = []string{"instance.create", "tool.create", "apikey.create"}
		base.Fix = []string{"Wait briefly and retry.", "Check your account quotas in the Tencent Cloud console."}
	case strings.HasPrefix(code, "INVALIDPARAMETER") || strings.HasPrefix(code, "MISSINGPARAMETER") || strings.HasPrefix(code, "INVALIDPARAMETERVALUE"):
		base.Kind = output.KindUsage
		base.ExitCode = output.ExitUsage
		base.Meaning = "One or more request parameters are invalid or missing."
		base.AffectedCommands = []string{}
		base.Fix = []string{"Check the command flags or --request payload.", "agr schema <command> -o json"}
	case code == "CLIENTERROR.NETWORKERROR":
		base.Kind = output.KindNetwork
		base.ExitCode = output.ExitNetwork
		base.Meaning = "The CLI received no Tencent Cloud API response, for example because DNS failed, the connection was refused or the request timed out. Failure.Details includes Stage=http_request, Operation and Endpoint when available."
		base.AffectedCommands = []string{}
		base.Fix = []string{"Check network connectivity, proxy settings and cloud_endpoint (AGR_CLOUD_ENDPOINT).", "agr doctor", "The request may have reached the service; check the operation's outcome before retrying."}
	default:
		base.Kind = output.KindGenericError
		base.ExitCode = output.ExitGenericError
		base.Meaning = fmt.Sprintf("Unknown error code. '%s' is not registered in AGR CLI — it may be a server-side error from the Tencent Cloud AGS API.", code)
		base.AffectedCommands = []string{}
		base.Fix = []string{"agr doctor", "Check the Tencent Cloud AGS API documentation for this error code."}
	}
	return base, true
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
