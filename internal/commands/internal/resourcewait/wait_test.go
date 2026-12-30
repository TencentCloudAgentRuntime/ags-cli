package resourcewait

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

func TestDefaults(t *testing.T) {
	if DefaultInterval != 5*time.Second {
		t.Fatalf("DefaultInterval = %s, want 5s", DefaultInterval)
	}
	if DefaultInitialInterval != 250*time.Millisecond {
		t.Fatalf("DefaultInitialInterval = %s, want 250ms", DefaultInitialInterval)
	}
	if DefaultTimeout != 10*time.Minute {
		t.Fatalf("DefaultTimeout = %s, want 10m", DefaultTimeout)
	}
}

func TestOptionsFromDepsInitialInterval(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		options := OptionsFromDeps(command.Deps{})
		if options.InitialInterval != DefaultInitialInterval {
			t.Fatalf("InitialInterval = %s, want %s", options.InitialInterval, DefaultInitialInterval)
		}
		if options.Interval != DefaultInterval || options.Timeout != DefaultTimeout {
			t.Fatalf("options = %#v", options)
		}
		if options.JitterFraction != DefaultJitterFraction {
			t.Fatalf("JitterFraction = %f, want %f", options.JitterFraction, DefaultJitterFraction)
		}
	})

	t.Run("interval override alone stays fixed", func(t *testing.T) {
		options := OptionsFromDeps(depsWithOptions(Options{Interval: 3 * time.Millisecond}))
		if options.InitialInterval != 3*time.Millisecond || options.Interval != 3*time.Millisecond || options.JitterFraction != 0 {
			t.Fatalf("options = %#v", options)
		}
	})

	t.Run("explicit initial interval and timeout", func(t *testing.T) {
		options := OptionsFromDeps(depsWithOptions(Options{
			InitialInterval: 5 * time.Millisecond,
			Interval:        20 * time.Millisecond,
			Timeout:         time.Second,
			JitterFraction:  0.2,
		}))
		if options.InitialInterval != 5*time.Millisecond || options.Interval != 20*time.Millisecond {
			t.Fatalf("options = %#v", options)
		}
		if options.Timeout != time.Second {
			t.Fatalf("Timeout = %s, want 1s", options.Timeout)
		}
		if options.JitterFraction != 0.2 {
			t.Fatalf("JitterFraction = %f, want 0.2", options.JitterFraction)
		}
	})
}

func TestBackoffIntervalDoesNotOverflow(t *testing.T) {
	const capInterval = time.Duration(1 << 62)
	for _, current := range []time.Duration{1<<61 + 1, capInterval} {
		if got := nextBackoffInterval(current, capInterval); got != capInterval {
			t.Errorf("nextBackoffInterval(%s, %s) = %s", current, capInterval, got)
		}
	}

	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		_, err := WaitForInstanceWithPolicy(t.Context(), "ins-1",
			func(context.Context, string) (apivalue.Object, error) {
				calls++
				if calls > 2 {
					t.Fatalf("unexpected third poll at %s", time.Since(start))
				}
				return apivalue.Object{"Status": "STARTING"}, nil
			}, InstancePolicy(OperationCreate),
			Options{Interval: capInterval, Timeout: capInterval + time.Second},
		)
		if err == nil || output.ClassifyError(err).Failure.Code != "WAIT_TIMEOUT" || calls != 2 {
			t.Fatalf("calls=%d error=%v; want two polls and a timeout", calls, err)
		}
	})
}

func TestJitteredIntervalStaysWithinBounds(t *testing.T) {
	const capInterval = 5 * time.Second
	for _, base := range []time.Duration{1, time.Second, 4800 * time.Millisecond, capInterval} {
		lower, upper := max(1, base-base/10), min(capInterval, base+base/10)
		for range 1000 {
			delay := jitteredInterval(base, capInterval, DefaultJitterFraction)
			if delay < lower || delay > upper {
				t.Fatalf("delay %s for base %s outside [%s, %s]", delay, base, lower, upper)
			}
		}
	}
	const maxDuration = time.Duration(1<<63 - 1)
	for range 1000 {
		if delay := jitteredInterval(maxDuration, maxDuration, DefaultJitterFraction); delay <= 0 || delay > maxDuration {
			t.Fatalf("jitter overflowed maximum duration: %s", delay)
		}
	}
}

func TestWaitForBacksOffExponentiallyUpToInterval(t *testing.T) {
	const (
		initial  = 10 * time.Millisecond
		maxDelay = 40 * time.Millisecond
	)
	statuses := []string{"STARTING", "STARTING", "STARTING", "STARTING", "STARTING", "RUNNING"}
	calls := 0
	var polls []time.Time
	_, err := WaitForInstanceWithPolicy(
		context.Background(),
		"ins-1",
		func(context.Context, string) (apivalue.Object, error) {
			polls = append(polls, time.Now())
			status := statuses[calls]
			calls++
			return apivalue.Object{"Status": status}, nil
		},
		InstancePolicy(OperationCreate),
		Options{InitialInterval: initial, Interval: maxDelay, Timeout: 5 * time.Second},
	)
	if err != nil {
		t.Fatalf("WaitForInstanceWithPolicy returned error: %v", err)
	}
	if len(polls) != len(statuses) {
		t.Fatalf("polls = %d, want %d", len(polls), len(statuses))
	}

	gaps := make([]time.Duration, 0, len(polls)-1)
	for i := 1; i < len(polls); i++ {
		gaps = append(gaps, polls[i].Sub(polls[i-1]))
	}
	// Expected schedule: 10ms, 20ms, 40ms, 40ms, 40ms. Timers never fire early,
	// so each gap has a safe lower bound; the cap check keeps the upper bound
	// generous enough for loaded CI machines.
	want := []time.Duration{initial, 2 * initial, maxDelay, maxDelay, maxDelay}
	if len(gaps) != len(want) {
		t.Fatalf("gaps = %v, want %d delays", gaps, len(want))
	}
	for i, delay := range want {
		if gaps[i] < delay*9/10 {
			t.Fatalf("gap[%d] = %s, want at least %s: %v", i, gaps[i], delay, gaps)
		}
		if gaps[i] > 8*delay {
			t.Fatalf("gap[%d] = %s, want near %s: %v", i, gaps[i], delay, gaps)
		}
	}
	if gaps[0] >= maxDelay {
		t.Fatalf("first poll delay = %s, want below cap %s", gaps[0], maxDelay)
	}
}

func depsWithOptions(options Options) command.Deps {
	return command.Deps{Wait: &options}
}

func TestWaitFlagAndRequested(t *testing.T) {
	flag := Flag()
	if flag.Name != "wait" || flag.Type != command.FlagBool || !flag.Workflow {
		t.Fatalf("Flag() = %#v", flag)
	}
	if flag.Usage != "Wait until the requested operation reaches a final outcome" {
		t.Fatalf("Flag().Usage = %q", flag.Usage)
	}
	if !Requested(command.Request{Flags: map[string]command.FlagValue{
		"wait": {Name: "wait", Type: command.FlagBool, Bool: true},
	}}) {
		t.Fatal("Requested should report true for --wait")
	}
}

func TestWaitForInstanceGetPollsUntilNonFailureTerminalState(t *testing.T) {
	statuses := []string{"STARTING", "RUNNING"}
	calls := 0
	got, err := WaitForInstance(context.Background(), "ins-1", func(context.Context, string) (apivalue.Object, error) {
		status := statuses[calls]
		calls++
		return apivalue.Object{"Status": status}, nil
	}, testOptions())
	if err != nil {
		t.Fatalf("WaitForInstance returned error: %v", err)
	}
	if calls != 2 || got.String("Status") != "RUNNING" {
		t.Fatalf("calls = %d, instance = %#v", calls, got)
	}
}

func TestWaitForToolGetPollsUntilNonFailureTerminalState(t *testing.T) {
	statuses := []string{"CREATING", "ACTIVE"}
	calls := 0
	got, err := WaitForTool(context.Background(), "tool-1", func(context.Context, string) (apivalue.Object, error) {
		status := statuses[calls]
		calls++
		return apivalue.Object{"Status": status}, nil
	}, testOptions())
	if err != nil {
		t.Fatalf("WaitForTool returned error: %v", err)
	}
	if calls != 2 || got.String("Status") != "ACTIVE" {
		t.Fatalf("calls = %d, tool = %#v", calls, got)
	}
}

func TestWaitPollsImmediately(t *testing.T) {
	status := "ACTIVE"
	_, err := WaitForTool(context.Background(), "tool-1", func(context.Context, string) (apivalue.Object, error) {
		return apivalue.Object{"Status": status}, nil
	}, Options{
		Interval: 50 * time.Millisecond,
		Timeout:  10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("WaitForTool returned error before its immediate first poll: %v", err)
	}
}

func TestWaitForInstanceGetReturnsFailureStateAsError(t *testing.T) {
	for _, status := range []string{
		"FAILED", "STARTING_FAILED", "STOPPING_FAILED", "STOP_FAILED",
		"PAUSE_FAILED", "RESUME_FAILED",
	} {
		t.Run(status, func(t *testing.T) {
			_, err := WaitForInstance(context.Background(), "ins-1", instanceStatusGetter(status), testOptions())
			assertWaitError(t, err, "WAIT_FAILED", status, OperationGet)
		})
	}
}

func TestWaitForToolGetReturnsFailedAsError(t *testing.T) {
	_, err := WaitForTool(context.Background(), "tool-1", toolStatusGetter("FAILED"), testOptions())
	assertWaitError(t, err, "WAIT_FAILED", "FAILED", OperationGet)
}

func TestWaitForInstancePauseUsesOperationOutcome(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		statuses := []string{"RUNNING", "PAUSING", "PAUSED"}
		calls := 0
		got, err := WaitForInstanceWithPolicy(
			context.Background(),
			"ins-1",
			func(context.Context, string) (apivalue.Object, error) {
				status := statuses[calls]
				calls++
				return apivalue.Object{"Status": status}, nil
			},
			InstancePolicy(OperationPause),
			testOptions(),
		)
		if err != nil || calls != 3 || got.String("Status") != "PAUSED" {
			t.Fatalf("calls = %d, instance = %#v, error = %v", calls, got, err)
		}
	})

	t.Run("backend rollback to running", func(t *testing.T) {
		statuses := []string{"PAUSING", "RUNNING"}
		calls := 0
		_, err := WaitForInstanceWithPolicy(
			context.Background(),
			"ins-1",
			func(context.Context, string) (apivalue.Object, error) {
				status := statuses[calls]
				calls++
				return apivalue.Object{"Status": status}, nil
			},
			InstancePolicy(OperationPause),
			testOptions(),
		)
		assertWaitError(t, err, "WAIT_FAILED", "RUNNING", OperationPause)
		if calls != 2 {
			t.Fatalf("calls = %d, want 2", calls)
		}
	})

	t.Run("running without observed progress times out", func(t *testing.T) {
		_, err := WaitForInstanceWithPolicy(
			context.Background(),
			"ins-1",
			instanceStatusGetter("RUNNING"),
			InstancePolicy(OperationPause),
			testOptions(),
		)
		assertWaitError(t, err, "WAIT_TIMEOUT", "RUNNING", OperationPause)
	})

	t.Run("preempted by stop", func(t *testing.T) {
		_, err := WaitForInstanceWithPolicy(
			context.Background(),
			"ins-1",
			instanceStatusGetter("STOPPED"),
			InstancePolicy(OperationPause),
			testOptions(),
		)
		assertWaitError(t, err, "WAIT_PREEMPTED", "STOPPED", OperationPause)
	})
}

func TestWaitForInstanceResumeUsesOperationOutcome(t *testing.T) {
	_, err := WaitForInstanceWithPolicy(
		context.Background(),
		"ins-1",
		instanceStatusGetter("RESUME_FAILED"),
		InstancePolicy(OperationResume),
		testOptions(),
	)
	assertWaitError(t, err, "WAIT_FAILED", "RESUME_FAILED", OperationResume)
}

func TestWaitForInstanceDeleteAcceptsBothStopFailureNames(t *testing.T) {
	for _, status := range []string{"STOPPING_FAILED", "STOP_FAILED"} {
		t.Run(status, func(t *testing.T) {
			_, err := WaitForInstanceWithPolicy(
				context.Background(),
				"ins-1",
				instanceStatusGetter(status),
				InstancePolicy(OperationDelete),
				testOptions(),
			)
			assertWaitError(t, err, "WAIT_FAILED", status, OperationDelete)
		})
	}
}

func TestWaitForToolCreateTreatsIsolatedAsUnavailable(t *testing.T) {
	_, err := WaitForToolWithPolicy(
		context.Background(),
		"tool-1",
		toolStatusGetter("ISOLATED"),
		ToolPolicy(OperationCreate),
		testOptions(),
	)
	assertWaitError(t, err, "WAIT_PREEMPTED", "ISOLATED", OperationCreate)
}

func TestUnknownStatusKeepsPolling(t *testing.T) {
	statuses := []string{"NEW_SERVER_STATE", "RUNNING"}
	calls := 0
	got, err := WaitForInstanceWithPolicy(
		context.Background(),
		"ins-1",
		func(context.Context, string) (apivalue.Object, error) {
			status := statuses[calls]
			calls++
			return apivalue.Object{"Status": status}, nil
		},
		InstancePolicy(OperationCreate),
		testOptions(),
	)
	if err != nil || calls != 2 || got.String("Status") != "RUNNING" {
		t.Fatalf("calls = %d, instance = %#v, error = %v", calls, got, err)
	}
}

func TestUnknownStatusTimesOutWithDiagnostics(t *testing.T) {
	status := "NEW_SERVER_STATE"
	_, err := WaitForInstanceWithPolicy(
		context.Background(),
		"ins-1",
		instanceStatusGetter(status),
		InstancePolicy(OperationCreate),
		Options{Interval: time.Millisecond, Timeout: 5 * time.Millisecond},
	)
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("error = %T %v, want *output.CLIError", err, err)
	}
	if cliErr.Failure.Code != "WAIT_TIMEOUT" || cliErr.Failure.Kind != output.KindTimeout {
		t.Fatalf("failure = %#v", cliErr.Failure)
	}
	details := cliErr.Failure.Details
	if details["LastStatus"] != status || details["Operation"] != string(OperationCreate) {
		t.Fatalf("details = %#v", details)
	}
	attempts, ok := details["Attempts"].(int)
	if !ok || attempts < 2 {
		t.Fatalf("Attempts = %#v, want at least 2", details["Attempts"])
	}
	if _, ok := details["Elapsed"]; !ok {
		t.Fatalf("details missing Elapsed: %#v", details)
	}
}

func TestWaitForToolDeleteTreatsOnlyNotFoundAsSuccess(t *testing.T) {
	t.Run("not found", func(t *testing.T) {
		options := testOptions()
		options.IsNotFound = isNotFoundError
		got, err := WaitForToolWithPolicy(
			context.Background(),
			"tool-1",
			func(context.Context, string) (apivalue.Object, error) {
				return nil, output.NewError(failure.ToolNotFound, "missing", "hint")
			},
			ToolPolicy(OperationDelete),
			options,
		)
		if err != nil || got != nil {
			t.Fatalf("tool = %#v, error = %v", got, err)
		}
	})

	t.Run("other error", func(t *testing.T) {
		options := testOptions()
		options.IsNotFound = isNotFoundError
		want := errors.New("network down")
		_, err := WaitForToolWithPolicy(
			context.Background(),
			"tool-1",
			func(context.Context, string) (apivalue.Object, error) {
				return nil, want
			},
			ToolPolicy(OperationDelete),
			options,
		)
		if !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
		var cliErr *output.CLIError
		if !errors.As(err, &cliErr) || cliErr.Failure.Details["ResourceId"] != "tool-1" {
			t.Fatalf("error = %T %v, failure = %#v", err, err, cliErr)
		}
	})

	t.Run("CLI error details", func(t *testing.T) {
		options := testOptions()
		options.IsNotFound = isNotFoundError
		want := output.NewCLIError(&output.Failure{
			Code:      "GET_FAILED",
			Kind:      output.KindNetwork,
			Message:   "network down",
			Hint:      "retry",
			Retryable: true,
			Details:   map[string]any{"RequestId": "req-1"},
		})
		_, err := WaitForToolWithPolicy(
			context.Background(),
			"tool-1",
			func(context.Context, string) (apivalue.Object, error) {
				return nil, want
			},
			ToolPolicy(OperationDelete),
			options,
		)
		if !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
		var cliErr *output.CLIError
		if !errors.As(err, &cliErr) {
			t.Fatalf("error = %T %v, want *output.CLIError", err, err)
		}
		if cliErr.Failure.Code != "GET_FAILED" || cliErr.Failure.Kind != output.KindNetwork || !cliErr.Failure.Retryable {
			t.Fatalf("failure = %#v", cliErr.Failure)
		}
		details := cliErr.Failure.Details
		if details["RequestId"] != "req-1" || details["ResourceType"] != "tool" || details["ResourceId"] != "tool-1" {
			t.Fatalf("details = %#v", details)
		}
		if details["Operation"] != string(OperationDelete) || details["LastStatus"] != "" || details["Attempts"] != 1 {
			t.Fatalf("wait details = %#v", details)
		}
	})
}

func TestWaitForDeploymentDeleteTreatsNotFoundAsSuccess(t *testing.T) {
	status := "DELETING"
	calls := 0
	options := testOptions()
	options.IsNotFound = isNotFoundError
	got, err := WaitForDeploymentDeletion(
		context.Background(),
		"dpl-1",
		func(context.Context, string) (apivalue.Object, error) {
			calls++
			if calls == 1 {
				return apivalue.Object{"Status": status}, nil
			}
			return nil, output.NewCLIError(&output.Failure{Code: "DEPLOYMENT_NOT_FOUND", Kind: output.KindNotFound, Message: "missing", Hint: "hint"})
		},
		options,
	)
	if err != nil || got != nil || calls != 2 {
		t.Fatalf("deployment = %#v, calls = %d, error = %v", got, calls, err)
	}
}

func TestWaitForDeploymentDeleteIncludesFailureReason(t *testing.T) {
	status := "DELETE_FAILED"
	reason := "ProviderError: sandbox cleanup failed"
	_, err := WaitForDeploymentDeletion(
		context.Background(),
		"dpl-1",
		func(context.Context, string) (apivalue.Object, error) {
			return apivalue.Object{"Status": status, "StatusReason": reason}, nil
		},
		testOptions(),
	)
	assertWaitError(t, err, "WAIT_FAILED", status, OperationDelete)
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("error = %T %v, want *output.CLIError", err, err)
	}
	if !strings.Contains(cliErr.Failure.Message, reason) || cliErr.Failure.Details["StatusReason"] != reason {
		t.Fatalf("failure = %#v, want status reason", cliErr.Failure)
	}
}

func TestWaitForDeploymentDeleteTimeoutSuggestsAValidCommand(t *testing.T) {
	status := "DELETING"
	_, err := WaitForDeploymentDeletion(
		context.Background(),
		"dpl-1",
		func(context.Context, string) (apivalue.Object, error) {
			return apivalue.Object{"Status": status}, nil
		},
		Options{Interval: time.Millisecond, Timeout: 5 * time.Millisecond},
	)
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("error = %T %v, want *output.CLIError", err, err)
	}
	if got, want := cliErr.Failure.Hint, "Inspect the resource with 'agr deployment get dpl-1'."; got != want {
		t.Fatalf("hint = %q, want %q", got, want)
	}
}

func TestWaitStopsWhenParentContextIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	status := "STARTING"
	_, err := WaitForInstance(ctx, "ins-1", func(context.Context, string) (apivalue.Object, error) {
		cancel()
		return apivalue.Object{"Status": status}, nil
	}, testOptions())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestWaitRetriesTransientRateLimitAcrossConcurrentWaiters(t *testing.T) {
	// Simulate 7 concurrent waiters sharing a strict per-window rate limit so
	// several read-only polls hit RequestLimitExceeded before succeeding.
	const (
		waiters       = 7
		windowBudget  = 6
		windowLength  = 15 * time.Millisecond
		successOnCall = 3
	)
	var (
		mu          sync.Mutex
		windowStart = time.Now()
		windowCount int
		throttled   atomic.Int32
	)
	pollCounts := make([]atomic.Int32, waiters)

	var wg sync.WaitGroup
	errs := make([]error, waiters)
	for i := range waiters {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := fmt.Sprintf("ins-%d", idx)
			_, errs[idx] = WaitForInstanceWithPolicy(
				context.Background(),
				id,
				func(context.Context, string) (apivalue.Object, error) {
					mu.Lock()
					now := time.Now()
					if now.Sub(windowStart) >= windowLength {
						windowStart = now
						windowCount = 0
					}
					if windowCount >= windowBudget {
						mu.Unlock()
						throttled.Add(1)
						if idx%2 == 0 {
							return nil, output.NewCLIError(&output.Failure{
								Code:      "RequestLimitExceeded",
								Kind:      output.KindRateLimit,
								Message:   "rate limited",
								Retryable: true,
							})
						}
						return nil, sdkerrors.NewTencentCloudSDKError("RequestLimitExceeded.UinLimitExceeded", "rate limited", "req-1")
					}
					windowCount++
					mu.Unlock()

					n := pollCounts[idx].Add(1)
					status := "STARTING"
					if n >= successOnCall {
						status = "RUNNING"
					}
					return apivalue.Object{"Status": status}, nil
				},
				InstancePolicy(OperationCreate),
				Options{
					InitialInterval: 5 * time.Millisecond,
					Interval:        20 * time.Millisecond,
					JitterFraction:  DefaultJitterFraction,
					Timeout:         2 * time.Second,
				},
			)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("waiter %d failed on transient rate limit: %v", i, err)
		}
	}
	if throttled.Load() == 0 {
		t.Fatal("expected test to exercise at least one RequestLimitExceeded response")
	}
}

func TestWaitRateLimitRespectsDeadlineAndDoesNotRetryNonThrottleErrors(t *testing.T) {
	t.Run("sustained rate limit times out cleanly", func(t *testing.T) {
		var calls int
		_, err := WaitForInstanceWithPolicy(
			context.Background(),
			"ins-1",
			func(context.Context, string) (apivalue.Object, error) {
				calls++
				return nil, output.NewCLIError(&output.Failure{
					Code:      "RequestLimitExceeded",
					Kind:      output.KindRateLimit,
					Message:   "rate limited",
					Retryable: true,
				})
			},
			InstancePolicy(OperationCreate),
			Options{
				InitialInterval: 5 * time.Millisecond,
				Interval:        10 * time.Millisecond,
				Timeout:         25 * time.Millisecond,
			},
		)
		assertWaitError(t, err, "WAIT_TIMEOUT", "", OperationCreate)
		if calls < 2 {
			t.Fatalf("calls = %d, want >= 2 before timeout", calls)
		}
	})

	t.Run("quota LimitExceeded fails immediately without retrying", func(t *testing.T) {
		var calls int
		_, err := WaitForInstanceWithPolicy(
			context.Background(),
			"ins-1",
			func(context.Context, string) (apivalue.Object, error) {
				calls++
				return nil, sdkerrors.NewTencentCloudSDKError("LimitExceeded.Quota", "quota exceeded", "req-1")
			},
			InstancePolicy(OperationCreate),
			Options{
				InitialInterval: 5 * time.Millisecond,
				Interval:        20 * time.Millisecond,
				Timeout:         200 * time.Millisecond,
			},
		)
		var cliErr *output.CLIError
		if !errors.As(err, &cliErr) || cliErr.Failure.Code != "LimitExceeded.Quota" || cliErr.Failure.Retryable ||
			cliErr.Failure.Details["RequestId"] != "req-1" || cliErr.Failure.Fix != "agr explain LimitExceeded.Quota" {
			t.Fatalf("lost quota failure while polling: %#v", cliErr)
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1 (non-throttle error must not retry)", calls)
		}
	})
}

func instanceStatusGetter(status string) func(context.Context, string) (apivalue.Object, error) {
	return func(context.Context, string) (apivalue.Object, error) {
		return apivalue.Object{"Status": status}, nil
	}
}

func toolStatusGetter(status string) func(context.Context, string) (apivalue.Object, error) {
	return func(context.Context, string) (apivalue.Object, error) {
		return apivalue.Object{"Status": status}, nil
	}
}

func assertWaitError(t *testing.T, err error, code, status string, operation Operation) {
	t.Helper()
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("error = %T %v, want *output.CLIError", err, err)
	}
	if cliErr.Failure.Code != code || cliErr.Failure.Details["LastStatus"] != status {
		t.Fatalf("failure = %#v", cliErr.Failure)
	}
	if cliErr.Failure.Details["Operation"] != string(operation) {
		t.Fatalf("operation details = %#v", cliErr.Failure.Details)
	}
}

func isNotFoundError(err error) bool {
	var cliErr *output.CLIError
	return errors.As(err, &cliErr) && cliErr.Failure != nil && cliErr.Failure.Kind == output.KindNotFound
}

func testOptions() Options {
	return Options{
		Interval: time.Millisecond,
		Timeout:  50 * time.Millisecond,
	}
}

// syncBuffer collects spinner output written from its own goroutine.
type syncBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestFormatWaitProgress(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  string
		elapsed time.Duration
		want    string
	}{
		{name: "no status no elapsed", want: "Waiting for instance ins-1..."},
		{name: "no status with elapsed", elapsed: 12 * time.Second, want: "Waiting for instance ins-1 (12s)..."},
		{name: "sub-second elapsed truncates", elapsed: 900 * time.Millisecond, want: "Waiting for instance ins-1..."},
		{name: "status with elapsed", status: "PAUSING", elapsed: 12 * time.Second, want: "Waiting for instance ins-1 (PAUSING, 12s)..."},
		{name: "status without elapsed", status: "PAUSING", want: "Waiting for instance ins-1 (PAUSING, 0s)..."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatWaitProgress("instance", "ins-1", tc.status, tc.elapsed, 0); got != tc.want {
				t.Fatalf("formatWaitProgress() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFormatWaitProgressPreservesStatusAndElapsed(t *testing.T) {
	const (
		resourceID = "hns-12345678/12"
		tail       = " (PUBLISHING, 3s)..."
	)
	for _, tt := range []struct {
		name, id string
		maxWidth int
		want     string
	}{
		{name: "full message fits", id: resourceID, maxWidth: 64, want: "Waiting for harness revision " + resourceID + tail},
		{name: "shorten ID", id: resourceID, maxWidth: 57, want: "Waiting for harness revision hns-1..." + tail},
		{name: "wide ID", id: "界界界界界界界界", maxWidth: 57, want: "Waiting for harness revision 界界..." + tail},
		{name: "shorten prefix", id: resourceID, maxWidth: 36, want: "Waiting hns-1..." + tail},
		{name: "drop ID", id: resourceID, maxWidth: 27, want: "Waiting" + tail},
		{name: "status and elapsed only", id: resourceID, maxWidth: 19, want: "(PUBLISHING, 3s)..."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := formatWaitProgress("harness revision", tt.id, "PUBLISHING", 3*time.Second, tt.maxWidth)
			if got != tt.want || progress.DisplayWidth(got) > tt.maxWidth {
				t.Errorf("formatWaitProgress() = %q, want %q within %d columns", got, tt.want, tt.maxWidth)
			}
		})
	}
}

func TestOptionsFromDepsForwardsSpinner(t *testing.T) {
	t.Run("forwards deps factory", func(t *testing.T) {
		want := progress.New(&syncBuffer{})
		deps := command.Deps{NewSpinner: func() *progress.Spinner { return want }}
		options := OptionsFromDeps(deps)
		if options.NewSpinner == nil || options.NewSpinner() != want {
			t.Fatalf("OptionsFromDeps did not forward deps.NewSpinner")
		}
	})

	t.Run("defaults to no-op when unset", func(t *testing.T) {
		options := OptionsFromDeps(command.Deps{})
		if options.NewSpinner == nil {
			t.Fatal("OptionsFromDeps left NewSpinner nil")
		}
		sp := options.NewSpinner()
		if sp == nil {
			t.Fatal("default spinner factory returned nil")
		}
		// A no-op spinner tolerates a full lifecycle without writing anywhere.
		sp.Start("ignored")
		sp.Cleanup()
	})

	t.Run("configured spinner overrides deps factory", func(t *testing.T) {
		configured := progress.New(&syncBuffer{})
		deps := command.Deps{
			NewSpinner: func() *progress.Spinner { return progress.New(&syncBuffer{}) },
			Wait:       &Options{NewSpinner: func() *progress.Spinner { return configured }},
		}
		options := OptionsFromDeps(deps)
		if options.NewSpinner == nil || options.NewSpinner() != configured {
			t.Fatalf("OptionsFromDeps ignored the configured NewSpinner")
		}
	})
}

func TestWaitForProgressLineFollowsStatusTransitions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stderr syncBuffer
		statuses := []string{"STARTING", "STARTING", "PAUSING", "PAUSED"}
		calls := 0
		_, err := WaitForInstanceWithPolicy(t.Context(), "ins-1",
			func(context.Context, string) (apivalue.Object, error) {
				status := statuses[calls]
				calls++
				return apivalue.Object{"Status": status}, nil
			},
			InstancePolicy(OperationPause),
			Options{
				InitialInterval: 500 * time.Millisecond,
				Interval:        500 * time.Millisecond,
				Timeout:         5 * time.Second,
				NewSpinner:      func() *progress.Spinner { return progress.New(&stderr) },
			},
		)
		if err != nil {
			t.Fatalf("waitFor returned error: %v", err)
		}
		if calls != len(statuses) {
			t.Fatalf("polls = %d, want %d", calls, len(statuses))
		}

		got := stderr.String()
		if !strings.Contains(got, "Waiting for instance ins-1 (STARTING, ") {
			t.Fatalf("stderr = %q, want a STARTING progress line", got)
		}
		if !strings.Contains(got, "Waiting for instance ins-1 (PAUSING, ") {
			t.Fatalf("stderr = %q, want a PAUSING progress line", got)
		}
		if !strings.HasSuffix(got, "\r\033[K") {
			t.Fatalf("stderr = %q, want the spinner line cleared on return", got)
		}
	})
}

func TestWaitForProgressUpdatesWhilePollBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stderr syncBuffer
		polling := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			calls := 0
			_, err := WaitForInstanceWithPolicy(t.Context(), "ins-1",
				func(context.Context, string) (apivalue.Object, error) {
					calls++
					if calls == 1 {
						return apivalue.Object{"Status": "PAUSING"}, nil
					}
					close(polling)
					time.Sleep(3 * time.Second)
					return apivalue.Object{"Status": "PAUSED"}, nil
				},
				InstancePolicy(OperationPause),
				Options{
					Interval:   500 * time.Millisecond,
					Timeout:    5 * time.Second,
					NewSpinner: func() *progress.Spinner { return progress.New(&stderr) },
				},
			)
			done <- err
		}()
		<-polling
		time.Sleep(560 * time.Millisecond)
		for elapsed := 1; elapsed <= 3; elapsed++ {
			synctest.Wait()
			want := fmt.Sprintf("Waiting for instance ins-1 (PAUSING, %ds)...", elapsed)
			if got := stderr.String(); !strings.HasSuffix(got, want) {
				t.Errorf("progress during blocked poll = %q, want a frame ending in %q", got, want)
			}
			if elapsed < 3 {
				time.Sleep(time.Second)
			}
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		got := stderr.String()
		if !strings.HasSuffix(got, "\r\033[K") {
			t.Fatalf("progress line was not cleared: %q", got)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if stderr.String() != got {
			t.Fatal("progress rendered after wait returned")
		}
	})
}

func TestWaitForProgressStaysSilentBeforeDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stderr syncBuffer
		_, err := WaitForToolWithPolicy(t.Context(), "tool-1",
			func(context.Context, string) (apivalue.Object, error) {
				return apivalue.Object{"Status": "ACTIVE"}, nil
			},
			ToolPolicy(OperationCreate),
			Options{
				Interval:   time.Second,
				Timeout:    5 * time.Second,
				NewSpinner: func() *progress.Spinner { return progress.New(&stderr) },
			},
		)
		if err != nil {
			t.Fatalf("waitFor returned error: %v", err)
		}
		if got := stderr.String(); got != "" {
			t.Fatalf("stderr = %q, want no output for a wait faster than %s", got, DefaultProgressDelay)
		}
	})
}

func TestWaitForProgressClearsLineOnFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stderr syncBuffer
		statuses := []string{"STARTING", "FAILED"}
		calls := 0
		_, err := WaitForInstanceWithPolicy(t.Context(), "ins-1",
			func(context.Context, string) (apivalue.Object, error) {
				status := statuses[calls]
				calls++
				return apivalue.Object{"Status": status}, nil
			},
			InstancePolicy(OperationCreate),
			Options{
				InitialInterval: 500 * time.Millisecond,
				Interval:        500 * time.Millisecond,
				Timeout:         5 * time.Second,
				NewSpinner:      func() *progress.Spinner { return progress.New(&stderr) },
			},
		)
		assertWaitError(t, err, "WAIT_FAILED", "FAILED", OperationCreate)

		got := stderr.String()
		if !strings.Contains(got, "Waiting for instance ins-1 (STARTING, ") {
			t.Fatalf("stderr = %q, want a progress line before the failure", got)
		}
		if !strings.HasSuffix(got, "\r\033[K") {
			t.Fatalf("stderr = %q, want the spinner line cleared before returning the error", got)
		}
	})
}

func TestWaitForProgressClearsLineOnTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stderr syncBuffer
		_, err := WaitForInstanceWithPolicy(t.Context(), "ins-1",
			func(context.Context, string) (apivalue.Object, error) {
				return apivalue.Object{"Status": "STARTING"}, nil
			},
			InstancePolicy(OperationCreate),
			Options{
				InitialInterval: 500 * time.Millisecond,
				Interval:        500 * time.Millisecond,
				Timeout:         1500 * time.Millisecond,
				NewSpinner:      func() *progress.Spinner { return progress.New(&stderr) },
			},
		)
		assertWaitError(t, err, "WAIT_TIMEOUT", "STARTING", OperationCreate)

		got := stderr.String()
		if !strings.Contains(got, "Waiting for instance ins-1 (STARTING, ") {
			t.Fatalf("stderr = %q, want a progress line during the wait", got)
		}
		if !strings.HasSuffix(got, "\r\033[K") {
			t.Fatalf("stderr = %q, want the spinner line cleared on timeout", got)
		}
	})
}

func TestWaitForInstanceTerminalStatusAfterThrottle(t *testing.T) {
	for _, status := range []string{"RUNNING", "FAILED"} {
		opts := OptionsFromDeps(command.Deps{Wait: &Options{Interval: time.Millisecond}})
		calls := 0
		var events []observe.Event
		ctx := observe.WithObserver(t.Context(), func(e observe.Event) { events = append(events, e) })
		_, err := WaitForInstance(ctx, "id", func(context.Context, string) (apivalue.Object, error) {
			calls++
			switch calls {
			case 1:
				return apivalue.Object{"Status": "STARTING"}, nil
			case 2:
				return nil, sdkerrors.NewTencentCloudSDKError("RequestLimitExceeded", "busy", "id")
			default:
				return apivalue.Object{"Status": status, "StopReason": "container exited"}, nil
			}
		}, opts)
		want := []observe.Event{{Phase: observe.WaitPoll, Count: 1}, {Phase: observe.WaitThrottled, Count: 2}, {Phase: observe.WaitPoll, Count: 3}}
		if !slices.Equal(events, want) {
			t.Fatalf("events=%v want=%v", events, want)
		}
		if err != nil && output.ClassifyError(err).Failure.Details["StopReason"] != "container exited" {
			t.Fatalf("missing stop reason: %v", err)
		}
		if (err != nil) != (status == "FAILED") || calls != 3 {
			t.Fatalf("status=%s calls=%d err=%v", status, calls, err)
		}
	}
}

func TestWaitTimeoutRetryability(t *testing.T) {
	for _, tc := range []struct {
		op        Operation
		retryable bool
	}{
		{OperationGet, true},
		{OperationCreate, false},
		{OperationFork, false},
		{OperationUpdate, false},
		{OperationPause, false},
		{OperationResume, false},
		{OperationDelete, false},
		{OperationPublish, false},
	} {
		t.Run(string(tc.op), func(t *testing.T) {
			err := waitContextError(t.Context(), "instance", "ins-1", Policy{Operation: tc.op}, "PENDING", 1, time.Now())
			var cliErr *output.CLIError
			if !errors.As(err, &cliErr) || cliErr.Failure.Code != "WAIT_TIMEOUT" || cliErr.Failure.Retryable != tc.retryable {
				t.Fatalf("expected WAIT_TIMEOUT with retryable=%t, got %+v", tc.retryable, cliErr)
			}
		})
	}
}

func TestWaitForToolDeleteConcurrentCancellation(t *testing.T) {
	authErr := sdkerrors.NewTencentCloudSDKError("AuthFailure.SignatureFailure", "invalid signature", "req-auth")
	for _, tc := range []struct {
		name     string
		pollErr  error
		wantCode string
	}{
		{"auth", authErr, "AuthFailure.SignatureFailure"},
		{"joined-auth", errors.Join(authErr, context.Canceled), "AuthFailure.SignatureFailure"},
		{"transport", sdkerrors.NewTencentCloudSDKError("ClientError.NetworkError", "network down", ""), "CANCELED"},
		{"parse-json", sdkerrors.NewTencentCloudSDKError("ClientError.ParseJsonError", "unexpected EOF", ""), "CANCELED"},
		{"wrapped-context", fmt.Errorf("poll: %w", context.Canceled), "CANCELED"},
		{"throttled", sdkerrors.NewTencentCloudSDKError("RequestLimitExceeded", "busy", ""), "CANCELED"},
		{"not-found", output.NewError(failure.ToolNotFound, "missing", ""), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			options := testOptions()
			options.IsNotFound = isNotFoundError
			_, err := WaitForToolWithPolicy(ctx, "sdt-1", func(context.Context, string) (apivalue.Object, error) {
				cancel()
				return nil, tc.pollErr
			}, ToolPolicy(OperationDelete), options)
			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("confirmed deletion failed: %v", err)
				}
				return
			}
			got := output.ClassifyError(err)
			if got == nil || got.Failure.Code != tc.wantCode {
				t.Fatalf("got %+v, want %s", got, tc.wantCode)
			}
			if tc.wantCode == "CANCELED" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("lost cancellation: %v", err)
				}
			} else if got.ExitCode != output.ExitAuthOrPermission || got.Failure.Details["RequestId"] != "req-auth" {
				t.Fatalf("exit=%d failure=%+v", got.ExitCode, got.Failure)
			}
		})
	}
}
