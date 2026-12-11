package apicontract_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("WAA computer configuration", Ordered, ContinueOnFailure, func() {
	var cli *testutil.CLI
	var toolID, toolName, imageID string
	var initial, updated map[string]any

	BeforeAll(func(ctx SpecContext) {
		cli = testutil.NewCLI()
		Expect(cli.Home).NotTo(Equal(os.TempDir()), "requires an isolated CLI home")
		cli.Timeout = 4 * time.Minute
		cli.ExtraEnv = append(cli.ExtraEnv, "AGR_NON_INTERACTIVE=1")
		DeferCleanup(cli.Cleanup)
		toolName = fmt.Sprintf("agr-e2e-waa-204-%d", time.Now().UnixNano())
		initial = waaConfig(1280, 720, "Write-Output 'agr-tool-initial'", 30)
		updated = waaConfig(1600, 900, "Write-Output 'agr-tool-updated'", 31)
		args := []string{"tool", "create", "--tool-type", "waa", "--network-configuration", `{"NetworkMode":"SANDBOX"}`}
		if source := strings.TrimSpace(os.Getenv("AGR_TEST_WAA_SOURCE_TOOL_ID")); source != "" {
			fixture := waaSuccessful(ctx, cli, "tool", "get", source)
			Expect(fixture["ToolType"]).To(Equal("waa"))
			Expect(fixture["Status"]).To(Equal("ACTIVE"))
			imageID, _ = waaSettings(fixture)["ImageId"].(string)
			args = []string{"tool", "fork", source}
		}
		for _, settings := range []map[string]any{initial, updated} {
			if imageID != "" {
				settings["ImageId"] = imageID
			}
		}
		GinkgoWriter.Printf("WAA run prefix=%s region=%s\n", toolName, cli.Config.Region)
		toolID = waaCreateTool(ctx, cli, toolName, append(args, "--computer-configuration", waaJSON(waaComputer(initial)))...)
	}, NodeTimeout(5*time.Minute))

	It("persists resolution and script settings through tool get and list", func(ctx SpecContext) {
		waaExpectSettings(waaSuccessful(ctx, cli, "tool", "get", toolID), initial)
		listed := waaSuccessful(ctx, cli, "tool", "list", "--tool-ids", toolID)
		rows, _ := listed["Items"].([]any)
		Expect(rows).To(HaveLen(1))
		tool, _ := rows[0].(map[string]any)
		Expect(tool["ToolId"]).To(Equal(toolID))
		waaExpectSettings(tool, initial)
		result := waaCall(ctx, cli, "tool", "get", toolID, "-o", "text")
		Expect(result.exit).To(BeZero(), "text tool get")
		Expect(result.problem).To(Succeed(), "text tool get")
	})

	It("updates resolution and script settings and preserves them on an unrelated update", func(ctx SpecContext) {
		waaSuccessful(ctx, cli, "tool", "update", toolID, "--computer-configuration", waaJSON(waaComputer(updated)))
		waaWaitToolSettings(ctx, cli, toolID, updated, "")
		waaSuccessful(ctx, cli, "tool", "update", toolID, "--description", toolName)
		waaWaitToolSettings(ctx, cli, toolID, updated, toolName)
	})

	It("forks tools with inherited or explicitly overridden WAA settings", func(ctx SpecContext) {
		inherited := waaCreateTool(ctx, cli, toolName+"-inherit", "tool", "fork", toolID)
		waaExpectSettings(waaSuccessful(ctx, cli, "tool", "get", inherited), updated)
		override := waaConfig(1920, 1080, "Write-Output 'agr-tool-fork'", 32)
		if imageID != "" {
			override["ImageId"] = imageID
		}
		overridden := waaCreateTool(ctx, cli, toolName+"-override", "tool", "fork", toolID,
			"--computer-configuration", waaJSON(waaComputer(override)))
		waaExpectSettings(waaSuccessful(ctx, cli, "tool", "get", overridden), override)
	})

	It("starts with a resolution and PowerShell override supplied by flag", func(ctx SpecContext) {
		settings := waaConfig(1920, 1080, "Write-Output 'agr-instance-flag'", 33)
		ready := waaStart(ctx, cli, toolID, "--tool-id", toolID, "--client-token", toolName+"-flag",
			"--timeout", "5m", "--start-mode", "WAIT_UNTIL_HEALTHY",
			"--computer-configuration", waaJSON(waaComputer(settings)))
		waaExpectSettings(ready, settings)
	})

	It("starts with a distinct resolution and PowerShell override supplied by request", func(ctx SpecContext) {
		settings := waaConfig(1280, 720, "Write-Output 'agr-instance-request'", 34)
		ready := waaStart(ctx, cli, toolID, "--request", waaJSON(map[string]any{
			"ToolId": toolID, "ClientToken": toolName + "-request", "Timeout": "5m",
			"StartMode": "WAIT_UNTIL_HEALTHY", "ComputerConfiguration": waaComputer(settings),
		}))
		waaExpectSettings(ready, settings)
	})

	It("starts with an explicitly empty script on a tool with a nonempty script", func(ctx SpecContext) {
		waaExpectSettings(waaSuccessful(ctx, cli, "tool", "get", toolID), updated)
		ready := waaStart(ctx, cli, toolID, "--tool-id", toolID, "--client-token", toolName+"-empty",
			"--timeout", "5m", "--start-mode", "WAIT_UNTIL_HEALTHY",
			"--computer-configuration", `{"WAAConfiguration":{"InitScript":{"Content":""}}}`)
		script, _ := waaSettings(ready)["InitScript"].(map[string]any)
		Expect(script["Content"]).To(Equal(""))
	})

	It("starts without ComputerConfiguration", func(ctx SpecContext) {
		ready := waaStart(ctx, cli, toolID, "--tool-id", toolID, "--client-token", toolName+"-omit", "--timeout", "5m",
			"--start-mode", "WAIT_UNTIL_HEALTHY")
		waaExpectSettings(ready, updated)
	})

	It("preserves structured cloud validation errors for out-of-range values", func(ctx SpecContext) {
		width := waaCall(ctx, cli, "instance", "create", "--tool-id", toolID, "--client-token", toolName+"-bad-width",
			"--computer-configuration", `{"WAAConfiguration":{"Resolution":{"Width":100,"Height":720}}}`)
		waaExpectInvalid(width, "Width")
		timeout := waaCall(ctx, cli, "instance", "create", "--request", waaJSON(map[string]any{
			"ToolId": toolID, "ClientToken": toolName + "-bad-timeout", "StartMode": "WAIT_UNTIL_HEALTHY",
			"ComputerConfiguration": waaComputer(waaConfig(1280, 720, "Write-Output 'agr-invalid'", 999)),
		}))
		waaExpectInvalid(timeout, "InitScript.TimeoutSeconds")
	})
})

func waaConfig(width, height int, script string, timeout int) map[string]any {
	return map[string]any{
		"Resolution": map[string]any{"Width": width, "Height": height},
		"InitScript": map[string]any{"Type": "powershell", "Content": script, "TimeoutSeconds": timeout},
	}
}

func waaComputer(settings map[string]any) map[string]any {
	return map[string]any{"WAAConfiguration": settings}
}

func waaJSON(value any) string {
	GinkgoHelper()
	encoded, err := json.Marshal(value)
	Expect(err).NotTo(HaveOccurred())
	return string(encoded)
}

func waaSettings(data map[string]any) map[string]any {
	computer, _ := data["ComputerConfiguration"].(map[string]any)
	settings, _ := computer["WAAConfiguration"].(map[string]any)
	return settings
}

func waaExpectSettings(data, want map[string]any) {
	GinkgoHelper()
	waaCheckSettings(Default, data, want)
}

func waaCheckSettings(g Gomega, data, want map[string]any) {
	GinkgoHelper()
	settings := waaSettings(data)
	for field, expected := range want {
		g.Expect(waaJSON(settings[field])).To(MatchJSON(waaJSON(expected)), "WAA configuration field %s", field)
	}
}

func waaWaitToolSettings(ctx context.Context, cli *testutil.CLI, id string, settings map[string]any, description string) {
	GinkgoHelper()
	// Updating an ACTIVE tool can leave its status unchanged while publishing the new settings.
	Eventually(ctx, func(g Gomega) {
		reply := waaCall(ctx, cli, "tool", "get", id)
		g.Expect(reply.success()).To(Succeed())
		data := reply.envelope.Data
		g.Expect(data["Status"]).To(Equal("ACTIVE"))
		if description != "" {
			g.Expect(data["Description"]).To(Equal(description))
		}
		waaCheckSettings(g, data, settings)
	}).WithTimeout(time.Minute).WithPolling(time.Second).Should(Succeed())
}

func waaCreateTool(ctx context.Context, cli *testutil.CLI, name string, args ...string) string {
	GinkgoHelper()
	var id string
	var rejected bool
	// Register recovery before create so an interrupted CLI can be reconciled by name.
	DeferCleanup(func(ctx SpecContext) {
		Expect(waaCleanTool(ctx, cli, waaToolTarget{Name: name, ID: id, Rejected: rejected}, waaCleanOptions{
			FindWindow: 30 * time.Second, RemoveWindow: 5 * time.Minute, Interval: 5 * time.Second,
		})).To(Succeed())
	}, NodeTimeout(6*time.Minute))
	created := waaCall(ctx, cli, append(args, "--tool-name", name, "--client-token", name, "--persistent=false")...)
	id = waaString(created.envelope.Data, "ToolId")
	rejected = id == "" && waaCreateDefinitelyRejected(created)
	Expect(created.success()).To(Succeed())
	Expect(id).NotTo(BeEmpty())
	tool := waaSuccessful(ctx, cli, "tool", "get", id, "--wait")
	Expect(tool["ToolName"]).To(Equal(name))
	Expect(tool["ToolType"]).To(Equal("waa"))
	Expect(tool["Status"]).To(Equal("ACTIVE"))
	return id
}

func waaStart(ctx context.Context, cli *testutil.CLI, toolID string, args ...string) map[string]any {
	GinkgoHelper()
	created := waaCall(ctx, cli, append([]string{"instance", "create"}, args...)...)
	id := waaString(created.envelope.Data, "InstanceId")
	if id != "" && created.envelope.Data["ToolId"] == toolID {
		DeferCleanup(func(ctx SpecContext) {
			Expect(waaCleanInstance(ctx, cli, toolID, id)).To(Succeed())
		}, NodeTimeout(5*time.Minute))
	}
	Expect(created.success()).To(Succeed())
	Expect(id).NotTo(BeEmpty())
	Expect(created.envelope.Data["ToolId"]).To(Equal(toolID))
	Expect(created.envelope.Data["Status"]).To(BeElementOf("STARTING", "RUNNING"))
	ready := waaSuccessful(ctx, cli, "instance", "get", id, "--wait")
	Expect(ready["InstanceId"]).To(Equal(id))
	Expect(ready["Status"]).To(Equal("RUNNING"))
	return ready
}

func waaExpectInvalid(result waaReply, field string) {
	GinkgoHelper()
	Expect(result.problem).To(Succeed())
	Expect(result.exit).To(Equal(2))
	Expect(result.envelope.Status).To(Equal("failed"))
	Expect(result.envelope.Failure).NotTo(BeNil())
	Expect(result.envelope.Failure.Code).To(Equal("InvalidParameterValue"))
	Expect(result.envelope.Failure.Kind).To(Equal("usage"))
	Expect(waaString(result.envelope.Failure.Details, "RequestId")).NotTo(BeEmpty(), "requires service validation")
	Expect(strings.Contains(result.envelope.Failure.Message, field)).To(BeTrue(), "cloud rejection did not identify %s", field)
}

type waaToolTarget struct {
	Name     string
	ID       string
	Rejected bool
}

type waaCleanOptions struct {
	FindWindow   time.Duration
	RemoveWindow time.Duration
	Interval     time.Duration
}

func waaPoll(ctx context.Context, window, interval time.Duration, step func(context.Context) (done bool, err error)) error {
	pollCtx, cancel := context.WithTimeout(ctx, window)
	defer cancel()

	var lastErr error
	for pollCtx.Err() == nil {
		done, err := step(pollCtx)
		if done {
			return err
		}
		lastErr = err
		select {
		case <-pollCtx.Done():
		case <-time.After(interval):
		}
	}
	return errors.Join(pollCtx.Err(), lastErr)
}

func waaCleanTool(ctx context.Context, cli cleanupRunner, target waaToolTarget, opts waaCleanOptions) error {
	if target.Rejected && target.ID == "" {
		return nil
	}

	var toolNameFilter string
	if target.ID == "" {
		filter, _ := json.Marshal([]map[string]any{{"Name": "tool-name", "Values": []string{target.Name}}})
		toolNameFilter = string(filter)
	}
	var ownedID string
	err := waaPoll(ctx, opts.FindWindow, opts.Interval, func(pollCtx context.Context) (bool, error) {
		id := target.ID
		if id == "" {
			listed := waaCall(pollCtx, cli, "tool", "list", "--filters", toolNameFilter, "--limit", "100")
			if err := listed.success(); err != nil {
				return waaIsNonRetryableReadError(listed), err
			}
			items, ok := listed.envelope.Data["Items"].([]any)
			if !ok {
				return false, fmt.Errorf("tool list for %q has no Items", target.Name)
			}
			for _, value := range items {
				row, _ := value.(map[string]any)
				candidateID := waaString(row, "ToolId")
				if candidateID == "" || waaString(row, "ToolName") != target.Name || waaString(row, "ToolType") != "waa" {
					continue
				}
				if id != "" {
					return true, fmt.Errorf("multiple WAA tools named %q", target.Name)
				}
				id = candidateID
			}
			if id == "" {
				return false, fmt.Errorf("tool %s not listed", target.Name)
			}
		}

		got := waaCall(pollCtx, cli, "tool", "get", id)
		if err := got.success(); err != nil {
			return waaIsNonRetryableReadError(got), err
		}
		data := got.envelope.Data
		reportedID := data["ToolId"]
		idRequired := target.ID == "" || (reportedID != nil && reportedID != "")
		if (idRequired && reportedID != id) ||
			waaString(data, "ToolName") != target.Name || waaString(data, "ToolType") != "waa" {
			return true, waaToolOwnershipError(id, target.Name, data)
		}
		ownedID = id
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("cleanup unverified: locate tool %s: %w", target.Name, err)
	}

	// The first sweep and the subsequent polls share one removal deadline.
	removeCtx, cancel := context.WithTimeout(ctx, opts.RemoveWindow)
	defer cancel()
	instanceErr := waaCleanInstances(removeCtx, cli, ownedID)
	deleteAccepted := false
	err = waaPoll(removeCtx, opts.RemoveWindow, opts.Interval, func(pollCtx context.Context) (bool, error) {
		observed := waaCall(pollCtx, cli, "tool", "get", ownedID)
		if observed.notFoundForTool() {
			return true, nil
		}
		observedErr := observed.success()
		if observedErr == nil {
			data := observed.envelope.Data
			reportedID := data["ToolId"]
			if (reportedID != nil && reportedID != "" && reportedID != ownedID) ||
				waaString(data, "ToolName") != target.Name || waaString(data, "ToolType") != "waa" {
				return true, waaToolOwnershipError(ownedID, target.Name, data)
			}
			status := waaString(data, "Status")
			if status == "DELETING" {
				deleteAccepted = true
			}
			observedErr = fmt.Errorf("tool %s still present with status %q", ownedID, status)
		}
		if deleteAccepted {
			return false, observedErr
		}

		deleted := waaCall(pollCtx, cli, "tool", "delete", ownedID)
		deleteErr := deleted.success()
		switch {
		case deleteErr == nil || deleted.notFoundForTool():
			deleteAccepted = true
			return false, observedErr
		case deleted.hasFailure() && deleted.failureCode() == "ResourceInUse.SandboxTool":
			instanceErr = waaCleanInstances(pollCtx, cli, ownedID)
			return false, deleteErr
		default:
			return waaIsNonRetryableWriteError(deleted), deleteErr
		}
	})
	if err != nil {
		return errors.Join(instanceErr, fmt.Errorf("cleanup unverified: remove tool %s: %w", ownedID, err))
	}
	GinkgoWriter.Printf("WAA cleanup verified tool=%s state=not_found\n", ownedID)
	return instanceErr
}

func waaToolOwnershipError(id, name string, data map[string]any) error {
	return fmt.Errorf("tool ownership mismatch: expected ID=%q Name=%q Type=%q, got ID=%q Name=%q Type=%q",
		id, name, "waa", waaString(data, "ToolId"), waaString(data, "ToolName"), waaString(data, "ToolType"))
}

// waaCreateDefinitelyRejected reports whether the service clearly rejected create
// without creating a tool, as opposed to a lost or ambiguous client response.
func waaCreateDefinitelyRejected(reply waaReply) bool {
	return waaIsExplicitRejection(reply) && waaString(reply.envelope.Failure.Details, "RequestId") != ""
}

func waaIsNonRetryableReadError(reply waaReply) bool {
	return !reply.notFound() && waaIsExplicitRejection(reply)
}

func waaIsNonRetryableWriteError(reply waaReply) bool {
	return reply.failureCode() != "ResourceInUse.SandboxTool" && waaIsNonRetryableReadError(reply)
}

func waaIsExplicitRejection(reply waaReply) bool {
	if !reply.hasFailure() {
		return false
	}
	kind := reply.failureKind()
	switch kind {
	case "timeout", "network", "server_error", "rate_limit":
		return false
	}
	code := reply.failureCode()
	if strings.HasPrefix(code, "FailedOperation") || strings.HasPrefix(code, "RequestLimitExceeded") ||
		strings.HasPrefix(code, "InternalError") {
		return false
	}
	return kind == "usage" || kind == "auth" || strings.HasPrefix(code, "InvalidParameter") ||
		strings.HasPrefix(code, "MissingParameter") || strings.HasPrefix(code, "AuthFailure") ||
		strings.HasPrefix(code, "UnauthorizedOperation")
}

func waaCleanInstances(ctx context.Context, cli cleanupRunner, toolID string) error {
	listed := waaCall(ctx, cli, "instance", "list", "--all", "--tool-id", toolID)
	if err := listed.success(); err != nil {
		return fmt.Errorf("list instances of tool %s: %w", toolID, err)
	}
	items, ok := listed.envelope.Data["Items"].([]any)
	if !ok {
		return fmt.Errorf("instance list for tool %s has no Items", toolID)
	}
	var instanceErr error
	for _, value := range items {
		row, _ := value.(map[string]any)
		id := waaString(row, "InstanceId")
		if id == "" || waaString(row, "ToolId") != toolID {
			continue
		}
		if err := waaCleanInstance(ctx, cli, toolID, id); err != nil {
			instanceErr = errors.Join(instanceErr, fmt.Errorf("instance %s: %w", id, err))
		}
	}
	return instanceErr
}

func waaCleanInstance(ctx context.Context, cli cleanupRunner, toolID, id string) error {
	owned := waaCall(ctx, cli, "instance", "get", id)
	if owned.notFound() {
		GinkgoWriter.Printf("WAA cleanup verified instance=%s state=not_found\n", id)
		return nil
	}
	if err := owned.success(); err != nil {
		return err
	}
	if owned.envelope.Data["ToolId"] != toolID {
		return fmt.Errorf("instance %s does not belong to tool %s", id, toolID)
	}
	if owned.envelope.Data["Status"] != "STOPPED" {
		deleted := waaCall(ctx, cli, "instance", "delete", id, "--wait", "--ignore-not-found")
		if err := deleted.success(); err != nil {
			return err
		}
	}
	observed := waaCall(ctx, cli, "instance", "get", id)
	switch {
	case observed.notFound():
		GinkgoWriter.Printf("WAA cleanup verified instance=%s state=not_found\n", id)
	case observed.success() == nil && observed.envelope.Data["Status"] == "STOPPED":
		GinkgoWriter.Printf("WAA cleanup verified instance=%s state=STOPPED\n", id)
	default:
		return fmt.Errorf("instance %s cleanup unverified: %s", id, observed.summary)
	}
	return nil
}

type waaReply struct {
	envelope testutil.Envelope
	exit     int
	problem  error
	summary  string
}

func (r waaReply) success() error {
	if r.problem != nil || r.exit != 0 || r.envelope.Status != "succeeded" || r.envelope.Failure != nil {
		return errors.New(r.summary)
	}
	return nil
}

func (r waaReply) hasFailure() bool {
	return r.problem == nil && r.exit > 0 && r.envelope.Status == "failed" && r.envelope.Failure != nil
}

func (r waaReply) notFound() bool {
	return r.hasFailure() && r.failureKind() == "not_found"
}

func (r waaReply) notFoundForTool() bool {
	code := r.failureCode()
	return r.notFound() && (code == "TOOL_NOT_FOUND" || code == "ResourceNotFound.SandboxTool")
}

func (r waaReply) failureCode() string {
	if r.envelope.Failure == nil {
		return ""
	}
	return r.envelope.Failure.Code
}

func (r waaReply) failureKind() string {
	if r.envelope.Failure == nil {
		return ""
	}
	return r.envelope.Failure.Kind
}

func waaSuccessful(ctx context.Context, cli *testutil.CLI, args ...string) map[string]any {
	GinkgoHelper()
	reply := waaCall(ctx, cli, args...)
	Expect(reply.success()).To(Succeed())
	return reply.envelope.Data
}

func waaString(fields map[string]any, name string) string {
	value, _ := fields[name].(string)
	return value
}

func waaCall(ctx context.Context, cli cleanupRunner, args ...string) waaReply {
	if len(args) == 3 && args[0] == "tool" && args[1] == "delete" {
		// Single-tool request mode preserves cloud failure codes in the envelope.
		request, _ := json.Marshal(map[string]string{"ToolId": args[2]})
		args = []string{"tool", "delete", "--request", string(request)}
	}
	textToolGet := len(args) == 5 && args[0] == "tool" && args[1] == "get" && args[3] == "-o" && args[4] == "text"
	if !textToolGet {
		args = append(args, "-o", "json")
	}
	started := time.Now()
	result := cli.Run(ctx, args...)
	reply := waaReply{exit: result.ExitCode}
	if textToolGet {
		if !strings.Contains(result.Stdout, args[2]) {
			reply.problem = errors.New("text tool get omitted the tool ID")
		}
	} else {
		decoder := json.NewDecoder(strings.NewReader(result.Stdout))
		decoder.UseNumber()
		if err := decoder.Decode(&reply.envelope); err != nil || reply.envelope.SchemaVersion != "agr.v1" ||
			decoder.Decode(new(json.RawMessage)) != io.EOF {
			reply.problem = errors.New("invalid agr.v1 envelope")
		}
	}
	if result.Stderr != "" {
		reply.problem = errors.Join(reply.problem, fmt.Errorf("stderr contains %d bytes", len(result.Stderr)))
	}
	// Raw output can contain script content, environment variables, and access tokens.
	// Keep logs and errors limited to the fields below.
	data := reply.envelope.Data
	requestID := waaString(data, "RequestId")
	if failure := reply.envelope.Failure; requestID == "" && failure != nil {
		requestID = waaString(failure.Details, "RequestId")
	}
	reply.summary = fmt.Sprintf("agr %s %s took %s exit=%d status=%s tool=%s instance=%s request=%s code=%s kind=%s diagnostic=%v",
		args[0], args[1], time.Since(started).Round(time.Millisecond), reply.exit, waaString(data, "Status"),
		waaString(data, "ToolId"), waaString(data, "InstanceId"), requestID, reply.failureCode(), reply.failureKind(), reply.problem)
	GinkgoWriter.Println(reply.summary)
	return reply
}
