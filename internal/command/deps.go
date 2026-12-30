package command

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
)

// Globals snapshots one invocation after configuration and flag resolution.
// Keep the original region/domain flags and endpoint presence for child processes.
type Globals struct {
	Output                     string
	IsJSON, IsNDJSON           bool
	NonInteractive, NoColor    bool
	Debug, DebugExplicit       bool
	ConfigFile, Region, Domain string
	CloudEndpoint              string
	CloudEndpointChanged       bool
	SecretID, SecretKey, Token string
	GenerateSkeleton           bool
}

// ValidateStream checks the output modes shared by exec and code run.
func (g Globals) ValidateStream(stream bool) error {
	if g.IsNDJSON && !stream {
		return output.NewError(failure.NDJSONRequiresStream, "-o ndjson can only be used with --stream", "Add --stream, or use -o json for a single envelope.")
	}
	if g.IsJSON && stream {
		return output.NewError(failure.StreamJSONConflict, "--stream cannot be used with -o json", "Use -o ndjson for machine-readable stream events, or remove --stream to get a JSON envelope.")
	}
	return nil
}

// ControlPlane executes mapped and workflow actions.
type ControlPlane interface {
	Call(context.Context, string, map[string]any) (apivalue.Object, error)
}

// RawCaller preserves the input JSON and raw API response metadata.
type RawCaller interface {
	RawCall(context.Context, string, []byte) (*controlplane.RawCallResult, error)
}

// InstanceGetter is the control-plane capability needed by Instance waiters.
type InstanceGetter interface {
	GetInstance(context.Context, string) (apivalue.Object, error)
}

// ToolGetter is the control-plane capability needed by Tool waiters.
type ToolGetter interface {
	GetTool(context.Context, string) (apivalue.Object, error)
}

type InstanceDeleter interface {
	DeleteInstance(context.Context, string) error
}

type ToolDeleter interface {
	DeleteTool(context.Context, string) error
}

type NotFoundClassifier interface{ IsNotFound(error) bool }

type DeploymentPlane interface {
	GetDeployment(context.Context, string) (apivalue.Object, error)
	GetDeploymentToken(context.Context, string) (apivalue.Object, error)
}

type DeploymentWaiter interface {
	GetDeployment(context.Context, string) (apivalue.Object, error)
	IsDeploymentNotFound(error) bool
}

// WaitOptions controls one wait operation.
type WaitOptions struct {
	// InitialInterval is the first polling delay; backoff doubles it up to
	// Interval. Zero selects DefaultInitialInterval in production defaults and
	// Interval when only Interval is set.
	InitialInterval time.Duration
	Interval        time.Duration
	Timeout         time.Duration
	IsNotFound      func(error) bool
	// JitterFraction is the maximum relative variation in each polling delay.
	JitterFraction float64
	// NewSpinner builds the progress spinner; nil keeps waiting silent.
	NewSpinner func() *progress.Spinner
}

// Deps contains execution-time services. Process-specific hooks such as ADB,
// PTY and proxy constructors stay with the modules that use them.
type Deps struct {
	MaxOutputBytes int
	InputSource    request.InputSource
	Observer       observe.Observer

	RedactScope *redact.SecretScope

	WatchSignals func(context.Context) (context.Context, context.CancelFunc)
	Globals      Globals
	Config       *config.Config
	IO           *iostreams.IOStreams
	Stdin        io.Reader
	Now          func() time.Time
	NewSpinner   func() *progress.Spinner
	Wait         *WaitOptions

	ControlPlane     ControlPlane
	RawAPI           RawCaller
	Instances        InstanceGetter
	Tools            ToolGetter
	InstanceDeletion InstanceDeleter
	ToolDeletion     ToolDeleter
	NotFound         NotFoundClassifier
	Deployments      DeploymentPlane
	DeploymentWait   DeploymentWaiter

	Sandbox                 func(context.Context, string) (*sandbox.Clients, error)
	AcquireInstanceToken    func(context.Context, string) (string, error)
	GetCachedTokenOrAcquire func(context.Context, string) (string, error)
	OverlayCreate           func(context.Context, string, string) (string, error)
	OverlayDelete           func(context.Context, string) error

	ClassifyError    func(error) *output.CLIError
	DiagnosticWriter func(io.Writer) io.Writer

	// PreserveCause keeps the raw error chain on diagnostics for the single-run
	// CLI (--debug). Embedded and MCP callers leave this false so errors.Unwrap
	// cannot leak unsanitized credentials.
	PreserveCause bool
}

// Redactor matches fixed and dynamically registered secrets together, including
// when a configured credential is a prefix of a longer token.
func (d Deps) Redactor() redact.Redactor {
	// A rejected inline request can still reach the diagnostic redactor.
	var auth config.AuthConfig
	if d.Config != nil || d.InputSource != request.InlineOnly {
		auth = config.Resolve(d.Config).Auth
	}
	secrets := []string{auth.SecretID, auth.SecretKey, auth.Token, d.Globals.SecretID, d.Globals.SecretKey, d.Globals.Token}
	return redact.New(d.RedactScope, secrets...)
}

// ClassifyRaw exposes unredacted diagnostics only for decisions made before
// redaction. Never return them to callers or mutate a classifier's result.
func (d Deps) ClassifyRaw(err error) *output.CLIError {
	if d.ClassifyError != nil {
		if classified := d.ClassifyError(err); classified != nil {
			return classified
		}
	}
	cfg := d.Config
	if cfg == nil && d.InputSource == request.InlineOnly {
		cfg = &config.Config{}
	}
	return client.ClassifyErrorWithConfig(err, cfg)
}

// Classify applies the request's redaction policy after any custom classifier.
func (d Deps) Classify(err error) *output.CLIError {
	classified := d.ClassifyRaw(err)
	if classified == nil {
		return classified
	}
	clean := *classified
	clean.Failure = d.Redactor().SanitizeFailure(classified.Failure)
	if !d.PreserveCause {
		clean.Cause = nil
	}
	return &clean
}

func (d Deps) Diagnostics() io.Writer {
	if d.DiagnosticWriter != nil {
		return d.DiagnosticWriter(d.IO.ErrOut)
	}
	return io.Discard
}

// Stderr prints workflow progress to the invocation's error stream.
func (d Deps) Stderr(format string, args ...any) { fmt.Fprintf(d.IO.ErrOut, format, args...) }
