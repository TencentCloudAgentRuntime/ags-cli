// Package resourcewait provides polling for resource lifecycle states.
package resourcewait

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
)

const (
	// DefaultInterval is the maximum polling interval reached by exponential
	// backoff.
	DefaultInterval = 5 * time.Second
	// DefaultInitialInterval is the first polling delay before exponential
	// backoff doubles it toward DefaultInterval.
	DefaultInitialInterval = 250 * time.Millisecond
	// DefaultJitterFraction varies polling delays by up to ten percent.
	DefaultJitterFraction = 0.1
	DefaultTimeout        = 10 * time.Minute
	// DefaultProgressDelay postpones the first progress line so fast waits
	// finish without writing to stderr at all.
	DefaultProgressDelay = 400 * time.Millisecond

	// OptionsKey allows focused tests to replace the default timing through
	// command.Deps.Values without exposing timing flags to CLI users.
	OptionsKey = "resourcewait.options"
)

// Operation identifies the command whose outcome a waiter is evaluating.
type Operation string

const (
	OperationGet     Operation = "get"
	OperationCreate  Operation = "create"
	OperationUpdate  Operation = "update"
	OperationPause   Operation = "pause"
	OperationResume  Operation = "resume"
	OperationDelete  Operation = "delete"
	OperationFork    Operation = "fork"
	OperationPublish Operation = "publish"
)

// Decision describes how a policy interprets one observed status.
type Decision int

const (
	Continue Decision = iota
	Success
	Failed
	Preempted
)

// Observation captures the current status and whether operation progress has
// already been observed during this wait.
type Observation struct {
	Status             string
	InProgressObserved bool
}

// Policy interprets resource statuses for one operation.
type Policy struct {
	Operation         Operation
	Decide            func(Observation) Decision
	IsInProgress      func(string) bool
	NotFoundIsSuccess bool
	TimeoutHint       func(string) string
	// FailureHint replaces the generic "agr <type> get <id>" hint for failed
	// or preempted outcomes when the inspect command differs.
	FailureHint func(string) string
}

// Options controls one wait operation.
type Options struct {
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

// InstanceGetter is the control-plane capability needed by Instance waiters.
type InstanceGetter interface {
	GetInstance(context.Context, string) (apivalue.Object, error)
}

// ToolGetter is the control-plane capability needed by Tool waiters.
type ToolGetter interface {
	GetTool(context.Context, string) (apivalue.Object, error)
}

// Flag returns the shared workflow flag used by supported commands.
func Flag() command.FlagSpec {
	return command.FlagSpec{
		Name:     "wait",
		Usage:    "Wait until the requested operation reaches a final outcome",
		Type:     command.FlagBool,
		Workflow: true,
	}
}

// Requested reports whether --wait was enabled for the request.
func Requested(req command.Request) bool {
	value, ok := req.Flags["wait"]
	return ok && value.Bool
}

// PreserveMutationMetadata carries side effects and warnings from the one-time
// mutation onto the final resource result returned after waiting.
func PreserveMutationMetadata(finalResult, mutationResult *command.Result) *command.Result {
	if finalResult == nil || mutationResult == nil {
		return finalResult
	}
	finalResult.Warnings = append([]string(nil), mutationResult.Warnings...)
	finalResult.Effects = append([]output.Effect(nil), mutationResult.Effects...)
	if mutationResult.MetaExtra != nil {
		finalResult.MetaExtra = make(map[string]any, len(mutationResult.MetaExtra))
		for key, value := range mutationResult.MetaExtra {
			finalResult.MetaExtra[key] = value
		}
	}
	return finalResult
}

// OptionsFromDeps returns production timing defaults, with a test-only
// dependency override when supplied by a command module test.
func OptionsFromDeps(deps command.Deps) Options {
	options := Options{
		InitialInterval: DefaultInitialInterval,
		Interval:        DefaultInterval,
		Timeout:         DefaultTimeout,
		JitterFraction:  DefaultJitterFraction,
		NewSpinner:      deps.Spinner,
	}
	if configured, ok := deps.Values[OptionsKey].(Options); ok {
		if configured.NewSpinner != nil {
			options.NewSpinner = configured.NewSpinner
		}
		if configured.Interval > 0 || configured.JitterFraction > 0 {
			options.JitterFraction = configured.JitterFraction
		}
		if configured.Interval > 0 {
			options.Interval = configured.Interval
			// Tests that override only Interval keep a fixed interval instead of
			// paying the production backoff ramp.
			if configured.InitialInterval <= 0 {
				options.InitialInterval = configured.Interval
			}
		}
		if configured.InitialInterval > 0 {
			options.InitialInterval = configured.InitialInterval
		}
		if configured.Timeout > 0 {
			options.Timeout = configured.Timeout
		}
		options.IsNotFound = configured.IsNotFound
	}
	return options
}

// InstancePolicy returns the backend-aligned status policy for an Instance
// operation.
func InstancePolicy(operation Operation) Policy {
	policy := Policy{
		Operation: operation,
		Decide: func(observation Observation) Decision {
			return decideInstanceStatus(operation, normalizeStatus(observation.Status), observation.InProgressObserved)
		},
	}
	if operation == OperationPause {
		policy.IsInProgress = func(status string) bool {
			return normalizeStatus(status) == "PAUSING"
		}
	}
	return policy
}

// ToolPolicy returns the backend-aligned status policy for a Tool operation.
func ToolPolicy(operation Operation) Policy {
	return Policy{
		Operation: operation,
		Decide: func(observation Observation) Decision {
			return decideToolStatus(operation, normalizeStatus(observation.Status))
		},
		NotFoundIsSuccess: operation == OperationDelete,
	}
}

func deploymentDeletePolicy() Policy {
	return Policy{
		Operation: OperationDelete,
		Decide: func(observation Observation) Decision {
			if normalizeStatus(observation.Status) == "DELETE_FAILED" {
				return Failed
			}
			return Continue
		},
		NotFoundIsSuccess: true,
		TimeoutHint: func(deploymentID string) string {
			return fmt.Sprintf("Inspect the resource with 'agr deployment get %s'.", deploymentID)
		},
	}
}

// WaitForInstance waits for an Instance to reach any non-failure terminal
// state, which is the contract used by instance get --wait.
func WaitForInstance[T any](
	ctx context.Context,
	instanceID string,
	get func(context.Context, string) (T, error),
	options Options,
) (T, error) {
	return WaitForInstanceWithPolicy(ctx, instanceID, get, InstancePolicy(OperationGet), options)
}

// WaitForInstanceWithPolicy waits for an Instance operation-specific outcome.
func WaitForInstanceWithPolicy[T any](
	ctx context.Context,
	instanceID string,
	get func(context.Context, string) (T, error),
	policy Policy,
	options Options,
) (T, error) {
	return waitFor(ctx, "instance", instanceID, get, func(instance T) string {
		value, _ := apivalue.Decode(instance)
		return value.String("Status")
	}, nil, policy, options)
}

// WaitForTool waits for a Tool to reach any non-failure terminal state, which
// is the contract used by tool get --wait.
func WaitForTool[T any](
	ctx context.Context,
	toolID string,
	get func(context.Context, string) (T, error),
	options Options,
) (T, error) {
	return WaitForToolWithPolicy(ctx, toolID, get, ToolPolicy(OperationGet), options)
}

// WaitForToolWithPolicy waits for a Tool operation-specific outcome.
func WaitForToolWithPolicy[T any](
	ctx context.Context,
	toolID string,
	get func(context.Context, string) (T, error),
	policy Policy,
	options Options,
) (T, error) {
	return waitFor(ctx, "tool", toolID, get, func(tool T) string {
		value, _ := apivalue.Decode(tool)
		return value.String("Status")
	}, nil, policy, options)
}

// WaitForDeploymentDeletion waits until a Deployment is absent or reports a
// terminal deletion failure.
func WaitForDeploymentDeletion[T any](
	ctx context.Context,
	deploymentID string,
	get func(context.Context, string) (T, error),
	options Options,
) (T, error) {
	return waitFor(ctx, "deployment", deploymentID, get, func(deployment T) string {
		value, _ := apivalue.Decode(deployment)
		return value.String("Status")
	}, func(deployment T) string {
		value, _ := apivalue.Decode(deployment)
		return value.String("StatusReason")
	}, deploymentDeletePolicy(), options)
}

// HarnessRevisionPublishPolicy treats SUPERSEDED as preempted: another revision
// finished publishing after this one, so it is no longer live.
func HarnessRevisionPublishPolicy(harnessID string, revision int64) Policy {
	inspect := fmt.Sprintf("agr harness revision get %s %d", harnessID, revision)
	return Policy{
		Operation: OperationPublish,
		Decide: func(observation Observation) Decision {
			switch normalizeStatus(observation.Status) {
			case "PUBLISHED":
				return Success
			case "PUBLISH_FAILED":
				return Failed
			case "SUPERSEDED":
				return Preempted
			default:
				return Continue
			}
		},
		FailureHint: func(string) string {
			return fmt.Sprintf("Read StatusReason with '%s', fix the cause, then retry with 'agr harness revision publish %s %d --wait'.", inspect, harnessID, revision)
		},
		TimeoutHint: func(string) string {
			return fmt.Sprintf("Publishing continues on the server. Check with '%s' or continue with 'agr harness revision publish %s %d --wait'.", inspect, harnessID, revision)
		},
	}
}

// WaitForHarnessRevisionPublish polls one revision until its publish outcome.
func WaitForHarnessRevisionPublish[T any](
	ctx context.Context,
	harnessID string,
	revision int64,
	get func(context.Context, string) (T, error),
	options Options,
) (T, error) {
	return waitFor(ctx, "harness revision", fmt.Sprintf("%s/%d", harnessID, revision), get, func(value T) string {
		object, _ := apivalue.Decode(value)
		return object.String("Status")
	}, func(value T) string {
		object, _ := apivalue.Decode(value)
		return object.String("StatusReason")
	}, HarnessRevisionPublishPolicy(harnessID, revision), options)
}

func harnessDeletePolicy() Policy {
	return Policy{
		Operation: OperationDelete,
		Decide: func(observation Observation) Decision {
			if normalizeStatus(observation.Status) == "DELETE_FAILED" {
				return Failed
			}
			return Continue
		},
		NotFoundIsSuccess: true,
		FailureHint: func(harnessID string) string {
			return fmt.Sprintf("Read StatusReason with 'agr harness get %s', then retry with 'agr harness delete %s --yes --wait'.", harnessID, harnessID)
		},
		TimeoutHint: func(harnessID string) string {
			return fmt.Sprintf("Deletion continues on the server. Check with 'agr harness get %s'.", harnessID)
		},
	}
}

// WaitForHarnessDeletion waits until a Harness is absent or DELETE_FAILED.
func WaitForHarnessDeletion[T any](
	ctx context.Context,
	harnessID string,
	get func(context.Context, string) (T, error),
	options Options,
) (T, error) {
	return waitFor(ctx, "harness", harnessID, get, func(value T) string {
		object, _ := apivalue.Decode(value)
		return object.String("Status")
	}, func(value T) string {
		object, _ := apivalue.Decode(value)
		return object.String("StatusReason")
	}, harnessDeletePolicy(), options)
}

func waitFor[T any](
	ctx context.Context,
	resourceType string,
	resourceID string,
	get func(context.Context, string) (T, error),
	statusOf func(T) string,
	statusReasonOf func(T) string,
	policy Policy,
	options Options,
) (T, error) {
	var zero T
	if options.Interval <= 0 {
		options.Interval = DefaultInterval
	}
	if options.Timeout <= 0 {
		options.Timeout = DefaultTimeout
	}
	// Exponential backoff: start at InitialInterval and double up to Interval.
	interval := options.InitialInterval
	if interval <= 0 || interval > options.Interval {
		interval = options.Interval
	}

	waitCtx, cancel := context.WithTimeout(ctx, options.Timeout)
	defer cancel()

	sp := progress.Nop()
	if options.NewSpinner != nil {
		if s := options.NewSpinner(); s != nil {
			sp = s
		}
	}
	defer sp.Cleanup()

	startedAt := time.Now()
	sp.StartAfter(DefaultProgressDelay, formatWaitProgress(resourceType, resourceID, "", 0, sp.MaxMessageWidth()))
	setWaitProgress := func(status string) {
		sp.UpdateFunc(func() string {
			return formatWaitProgress(resourceType, resourceID, status, time.Since(startedAt), sp.MaxMessageWidth())
		})
	}
	setWaitProgress("")
	lastStatus := ""
	attempts := 0
	inProgressObserved := false
	for {
		attempts++
		resource, err := get(waitCtx, resourceID)
		if err != nil {
			if waitCtx.Err() != nil {
				return zero, waitContextError(ctx, resourceType, resourceID, policy, lastStatus, attempts, startedAt)
			}
			if policy.NotFoundIsSuccess && options.IsNotFound != nil && options.IsNotFound(err) {
				return zero, nil
			}
			// Read-only status queries can hit transient API throttling when
			// multiple --wait callers run concurrently. Back off and retry
			// within the existing wait deadline rather than abandoning an
			// in-flight server mutation.
			if client.IsRequestLimitExceeded(err) {
				delay := jitteredInterval(interval, options.Interval, options.JitterFraction)
				setWaitProgress(lastStatus)
				if waitErr := waitForNextPoll(waitCtx, delay); waitErr != nil {
					return zero, waitContextError(ctx, resourceType, resourceID, policy, lastStatus, attempts, startedAt)
				}
				interval = nextBackoffInterval(interval, options.Interval)
				continue
			}
			return zero, annotateWaitError(err, resourceType, resourceID, policy.Operation, lastStatus, attempts, startedAt)
		}

		lastStatus = strings.TrimSpace(statusOf(resource))
		statusReason := ""
		if statusReasonOf != nil {
			statusReason = strings.TrimSpace(statusReasonOf(resource))
		}
		if policy.IsInProgress != nil && policy.IsInProgress(lastStatus) {
			inProgressObserved = true
		}
		switch policy.Decide(Observation{Status: lastStatus, InProgressObserved: inProgressObserved}) {
		case Success:
			return resource, nil
		case Failed:
			return zero, withFailureHint(waitStatusError("WAIT_FAILED", output.KindGenericError, resourceType, resourceID, policy.Operation, lastStatus, statusReason, attempts, startedAt), policy, resourceID)
		case Preempted:
			return zero, withFailureHint(waitStatusError("WAIT_PREEMPTED", output.KindConflict, resourceType, resourceID, policy.Operation, lastStatus, statusReason, attempts, startedAt), policy, resourceID)
		case Continue:
		}

		setWaitProgress(lastStatus)
		delay := jitteredInterval(interval, options.Interval, options.JitterFraction)
		if err := waitForNextPoll(waitCtx, delay); err != nil {
			return zero, waitContextError(ctx, resourceType, resourceID, policy, lastStatus, attempts, startedAt)
		}
		interval = nextBackoffInterval(interval, options.Interval)
	}
}

func formatWaitProgress(resourceType, resourceID, status string, elapsed time.Duration, maxWidth int) string {
	prefix := fmt.Sprintf("Waiting for %s ", resourceType)
	roundedElapsed := elapsed.Truncate(time.Second)
	tail := "..."
	switch {
	case status != "":
		tail = fmt.Sprintf(" (%s, %s)...", status, roundedElapsed)
	case roundedElapsed > 0:
		tail = fmt.Sprintf(" (%s)...", roundedElapsed)
	}
	message := prefix + resourceID + tail
	if maxWidth <= 0 || progress.DisplayWidth(message) <= maxWidth {
		return message
	}

	tailWidth := progress.DisplayWidth(tail)
	if available := maxWidth - progress.DisplayWidth(prefix) - tailWidth; available >= 4 {
		return prefix + progress.TruncateToWidth(resourceID, available) + tail
	}
	const shortPrefix = "Waiting "
	if available := maxWidth - len(shortPrefix) - tailWidth; available >= 4 {
		return shortPrefix + progress.TruncateToWidth(resourceID, available) + tail
	}
	if maxWidth >= len("Waiting")+tailWidth {
		return "Waiting" + tail
	}
	return strings.TrimLeft(tail, " ")
}

func nextBackoffInterval(current, maxInterval time.Duration) time.Duration {
	if current > maxInterval/2 {
		return maxInterval
	}
	return current * 2
}

func jitteredInterval(interval, maxInterval time.Duration, fraction float64) time.Duration {
	if fraction > 0 {
		offset := float64(interval) * ((2*rand.Float64() - 1) * fraction)
		// Check the bounds before converting back to time.Duration or adding
		// the offset, since the upper bound can be close to MaxInt64.
		switch {
		case offset <= float64(1-interval):
			return 1
		case offset >= float64(maxInterval-interval):
			return maxInterval
		default:
			return interval + time.Duration(offset)
		}
	}
	return interval
}

type annotatedWaitError struct {
	cause      error
	classified *output.CLIError
}

func (e *annotatedWaitError) Error() string { return e.cause.Error() }

func (e *annotatedWaitError) Unwrap() []error { return []error{e.classified, e.cause} }

func annotateWaitError(
	err error,
	resourceType string,
	resourceID string,
	operation Operation,
	lastStatus string,
	attempts int,
	startedAt time.Time,
) error {
	classified := output.ClassifyError(err)
	failure := *classified.Failure
	details := make(map[string]any, len(failure.Details)+6)
	for key, value := range failure.Details {
		details[key] = value
	}
	for key, value := range waitDetails(resourceType, resourceID, operation, lastStatus, attempts, startedAt) {
		if _, exists := details[key]; !exists {
			details[key] = value
		}
	}
	failure.Details = details

	return &annotatedWaitError{
		cause: err,
		classified: &output.CLIError{
			Failure:  &failure,
			ExitCode: classified.ExitCode,
		},
	}
}

func decideInstanceStatus(operation Operation, status string, inProgressObserved bool) Decision {
	switch operation {
	case OperationCreate:
		switch status {
		case "RUNNING":
			return Success
		case "FAILED", "STARTING_FAILED", "STOPPING_FAILED", "STOP_FAILED", "PAUSE_FAILED", "RESUME_FAILED":
			return Failed
		case "PAUSED", "STOPPED":
			return Preempted
		default:
			return Continue
		}
	case OperationUpdate:
		switch status {
		case "RUNNING", "PAUSED", "STOPPED":
			return Success
		case "FAILED", "STARTING_FAILED", "STOPPING_FAILED", "STOP_FAILED", "PAUSE_FAILED", "RESUME_FAILED":
			return Failed
		default:
			return Continue
		}
	case OperationPause:
		switch status {
		case "PAUSED":
			return Success
		case "RUNNING":
			if inProgressObserved {
				return Failed
			}
			return Continue
		case "FAILED", "STARTING_FAILED", "PAUSE_FAILED", "RESUME_FAILED":
			return Failed
		case "STOPPED", "STOPPING_FAILED", "STOP_FAILED":
			return Preempted
		default:
			return Continue
		}
	case OperationResume:
		switch status {
		case "RUNNING":
			return Success
		case "FAILED", "STARTING_FAILED", "PAUSE_FAILED", "RESUME_FAILED":
			return Failed
		case "STOPPED", "STOPPING_FAILED", "STOP_FAILED":
			return Preempted
		default:
			return Continue
		}
	case OperationDelete:
		switch status {
		case "STOPPED":
			return Success
		case "STOPPING_FAILED", "STOP_FAILED":
			return Failed
		default:
			return Continue
		}
	default:
		switch status {
		case "RUNNING", "PAUSED", "STOPPED":
			return Success
		case "FAILED", "STARTING_FAILED", "STOPPING_FAILED", "STOP_FAILED", "PAUSE_FAILED", "RESUME_FAILED":
			return Failed
		default:
			return Continue
		}
	}
}

func decideToolStatus(operation Operation, status string) Decision {
	switch operation {
	case OperationCreate, OperationFork:
		switch status {
		case "ACTIVE":
			return Success
		case "FAILED":
			return Failed
		case "ISOLATED":
			return Preempted
		default:
			return Continue
		}
	case OperationUpdate:
		switch status {
		case "ACTIVE", "ISOLATED":
			return Success
		case "FAILED":
			return Failed
		default:
			return Continue
		}
	case OperationDelete:
		return Continue
	default:
		switch status {
		case "ACTIVE", "ISOLATED":
			return Success
		case "FAILED":
			return Failed
		default:
			return Continue
		}
	}
}

func normalizeStatus(status string) string {
	return strings.ToUpper(strings.TrimSpace(status))
}

func waitStatusError(
	code string,
	kind string,
	resourceType string,
	resourceID string,
	operation Operation,
	status string,
	statusReason string,
	attempts int,
	startedAt time.Time,
) *output.CLIError {
	message := fmt.Sprintf("%s %s %s finished with status %q", resourceType, resourceID, operation, status)
	hint := fmt.Sprintf("Inspect the resource with 'agr %s get %s'.", resourceType, resourceID)
	if code == "WAIT_PREEMPTED" {
		message = fmt.Sprintf("%s %s %s was preempted; current status is %q", resourceType, resourceID, operation, status)
	}
	if statusReason != "" {
		message += ": " + statusReason
	}
	details := waitDetails(resourceType, resourceID, operation, status, attempts, startedAt)
	if statusReason != "" {
		details["StatusReason"] = statusReason
	}
	return output.NewCLIError(&output.Failure{
		Code:    code,
		Kind:    kind,
		Message: message,
		Hint:    hint,
		Details: details,
	})
}

func withFailureHint(err *output.CLIError, policy Policy, resourceID string) error {
	if policy.FailureHint != nil {
		err.Failure.Hint = policy.FailureHint(resourceID)
	}
	return err
}

func waitForNextPoll(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func waitContextError(
	parent context.Context,
	resourceType string,
	resourceID string,
	policy Policy,
	lastStatus string,
	attempts int,
	startedAt time.Time,
) error {
	if err := parent.Err(); err != nil {
		return err
	}
	hint := fmt.Sprintf("Run 'agr %s get %s --wait' to continue waiting.", resourceType, resourceID)
	if policy.TimeoutHint != nil {
		hint = policy.TimeoutHint(resourceID)
	}
	return output.NewCLIError(&output.Failure{
		Code:      "WAIT_TIMEOUT",
		Kind:      output.KindTimeout,
		Message:   fmt.Sprintf("timed out waiting for %s %s %s", resourceType, resourceID, policy.Operation),
		Hint:      hint,
		Retryable: true,
		Details:   waitDetails(resourceType, resourceID, policy.Operation, lastStatus, attempts, startedAt),
	})
}

func waitDetails(
	resourceType string,
	resourceID string,
	operation Operation,
	lastStatus string,
	attempts int,
	startedAt time.Time,
) map[string]any {
	return map[string]any{
		"ResourceType": resourceType,
		"ResourceId":   resourceID,
		"Operation":    string(operation),
		"LastStatus":   lastStatus,
		"Attempts":     attempts,
		"Elapsed":      time.Since(startedAt).Round(time.Millisecond).String(),
	}
}
