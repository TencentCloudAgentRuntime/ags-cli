package apicontract_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"os"
	"slices"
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
		Expect(len(rows)).To(Equal(1), "tool list returned %d items for %s", len(rows), toolID)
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
		Expect(script["Content"] == "").To(BeTrue(),
			"resource %s WAA configuration field InitScript.Content did not match expected settings", waaResourceID(ready))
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
	resourceID := waaResourceID(data)
	settings := waaSettings(data)
	for field, expected := range want {
		g.Expect(waaJSONEqual(settings[field], expected)).To(BeTrue(),
			"resource %s WAA configuration field %s did not match expected settings", resourceID, field)
	}
}

func waaResourceID(data map[string]any) string {
	return cmp.Or(waaString(data, "ToolId"), waaString(data, "InstanceId"))
}

func waaJSONEqual(got, want any) bool {
	normalize := func(value any) (any, error) {
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(encoded))
		decoder.UseNumber()
		var decoded any
		err = decoder.Decode(&decoded)
		return decoded, err
	}
	gotJSON, gotErr := normalize(got)
	wantJSON, wantErr := normalize(want)
	return gotErr == nil && wantErr == nil && waaEqualDecodedJSON(gotJSON, wantJSON)
}

func waaEqualDecodedJSON(got, want any) bool {
	switch got := got.(type) {
	case json.Number:
		want, ok := want.(json.Number)
		if !ok {
			return false
		}
		gotNumber, gotOK := new(big.Rat).SetString(got.String())
		wantNumber, wantOK := new(big.Rat).SetString(want.String())
		return gotOK && wantOK && gotNumber.Cmp(wantNumber) == 0
	case map[string]any:
		want, ok := want.(map[string]any)
		return ok && maps.EqualFunc(got, want, waaEqualDecodedJSON)
	case []any:
		want, ok := want.([]any)
		return ok && slices.EqualFunc(got, want, waaEqualDecodedJSON)
	default:
		return got == want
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
		}, NodeTimeout(6*time.Minute))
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
				if candidateID == "" || !waaToolMatches(row, candidateID, target.Name) {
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
		if !waaToolMatches(data, id, target.Name) {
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
	instanceErr := waaCleanInstances(removeCtx, cli, ownedID, opts)
	deleteAttempted := false
	err = waaPoll(removeCtx, opts.RemoveWindow, opts.Interval, func(pollCtx context.Context) (bool, error) {
		observed := waaCall(pollCtx, cli, "tool", "get", ownedID)
		var observedErr error
		if observed.notFoundForTool() {
			if deleteAttempted {
				return true, nil
			}
			observedErr = fmt.Errorf("tool %s not found before delete", ownedID)
		} else {
			if err := observed.success(); err != nil {
				return waaIsNonRetryableReadError(observed), err
			}
			data := observed.envelope.Data
			if !waaToolMatches(data, ownedID, target.Name) {
				return true, waaToolOwnershipError(ownedID, target.Name, data)
			}
			status := waaString(data, "Status")
			observedErr = fmt.Errorf("tool %s still present with status %q", ownedID, status)
			if status == "DELETING" {
				deleteAttempted = true
				return false, observedErr
			}
		}

		deleted := waaCall(pollCtx, cli, "tool", "delete", ownedID)
		deleteAttempted = true
		deleteErr := deleted.success()
		switch {
		case deleteErr == nil || deleted.notFoundForTool():
			return false, observedErr
		case deleted.hasFailure() && deleted.failureCode() == "ResourceInUse.SandboxTool":
			instanceErr = waaCleanInstances(pollCtx, cli, ownedID, opts)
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

func waaToolMatches(data map[string]any, expectedID, expectedName string) bool {
	return waaString(data, "ToolId") == expectedID && waaString(data, "ToolName") == expectedName &&
		waaString(data, "ToolType") == "waa"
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
	if !reply.hasFailure() || waaIsUncertainFailure(reply) {
		return false
	}
	kind, code := reply.failureKind(), reply.failureCode()
	return kind == "usage" || kind == "auth" || strings.HasPrefix(code, "InvalidParameter") ||
		strings.HasPrefix(code, "MissingParameter") || strings.HasPrefix(code, "AuthFailure") ||
		strings.HasPrefix(code, "UnauthorizedOperation")
}

func waaIsUncertainFailure(reply waaReply) bool {
	kind := reply.failureKind()
	switch kind {
	case "timeout", "network", "server_error", "rate_limit":
		return true
	}
	code := reply.failureCode()
	return strings.HasPrefix(code, "FailedOperation") || strings.HasPrefix(code, "RequestLimitExceeded") ||
		strings.HasPrefix(code, "InternalError")
}

func waaCleanInstances(ctx context.Context, cli cleanupRunner, toolID string, opts waaCleanOptions) error {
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
		if err := waaCleanInstanceWithOptions(ctx, cli, toolID, id, opts); err != nil {
			instanceErr = errors.Join(instanceErr, fmt.Errorf("instance %s: %w", id, err))
		}
	}
	return instanceErr
}

func waaCleanInstance(ctx context.Context, cli cleanupRunner, toolID, id string) error {
	return waaCleanInstanceWithOptions(ctx, cli, toolID, id, waaCleanOptions{
		FindWindow: 30 * time.Second, Interval: 5 * time.Second,
	})
}

func waaCleanInstanceWithOptions(ctx context.Context, cli cleanupRunner, toolID, id string, opts waaCleanOptions) error {
	var stopped bool
	if err := waaPoll(ctx, opts.FindWindow, opts.Interval, func(pollCtx context.Context) (bool, error) {
		owned := waaCall(pollCtx, cli, "instance", "get", id)
		if owned.notFoundForInstance() {
			return true, nil
		}
		if err := owned.success(); err != nil {
			return waaIsNonRetryableReadError(owned), err
		}
		if waaString(owned.envelope.Data, "ToolId") != toolID {
			return true, fmt.Errorf("instance %s does not belong to tool %s", id, toolID)
		}
		stopped = waaString(owned.envelope.Data, "Status") == "STOPPED"
		return true, nil
	}); err != nil {
		return err
	}

	var deleteErr error
	if !stopped {
		deleted := waaCall(ctx, cli, "instance", "delete", id, "--wait", "--ignore-not-found")
		deleteErr = deleted.success()
		if deleteErr != nil && deleted.envelope.Status == "failed" &&
			deleted.failureCode() != "PARTIAL_DELETE_FAILED" && waaIsNonRetryableWriteError(deleted) {
			return deleteErr
		}
	}

	if err := waaPoll(ctx, opts.FindWindow, opts.Interval, func(pollCtx context.Context) (bool, error) {
		observed := waaCall(pollCtx, cli, "instance", "get", id)
		if observed.notFoundForInstance() {
			GinkgoWriter.Printf("WAA cleanup verified instance=%s state=not_found\n", id)
			return true, nil
		}
		if err := observed.success(); err != nil {
			return waaIsNonRetryableReadError(observed), fmt.Errorf("instance %s cleanup unverified: %w", id, err)
		}
		if waaString(observed.envelope.Data, "ToolId") != toolID {
			return true, fmt.Errorf("instance %s does not belong to tool %s", id, toolID)
		}
		status := waaString(observed.envelope.Data, "Status")
		if status != "STOPPED" {
			return false, fmt.Errorf("instance %s cleanup unverified: still present with status %q", id, status)
		}
		GinkgoWriter.Printf("WAA cleanup verified instance=%s state=STOPPED\n", id)
		return true, nil
	}); err != nil {
		return errors.Join(deleteErr, err)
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
	return r.problem == nil && r.exit > 0 && r.envelope.Failure != nil &&
		(r.envelope.Status == "failed" || r.envelope.Status == "partial")
}

func (r waaReply) notFound() bool {
	return r.hasFailure() && r.failureKind() == "not_found"
}

func (r waaReply) notFoundForTool() bool {
	code := r.failureCode()
	return r.notFound() && (code == "TOOL_NOT_FOUND" || code == "ResourceNotFound.SandboxTool")
}

func (r waaReply) notFoundForInstance() bool {
	code := r.failureCode()
	return r.notFound() && (code == "INSTANCE_NOT_FOUND" || code == "ResourceNotFound.SandboxInstance")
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
