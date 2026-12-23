package apicontract_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Opt in explicitly: these tests use a real account and the configured endpoint.
func TestAPISyncLive(t *testing.T) {
	if os.Getenv("AGR_TEST_API_SYNC_LIVE") != "1" {
		t.Skip("set AGR_TEST_API_SYNC_LIVE=1 to run real API contract tests")
	}
	testutil.RunSpecs(t, "AGS API sync live contract")
}

var _ = BeforeSuite(testutil.SetupSuite)
var _ = AfterSuite(testutil.CleanupSuite)

var _ = Describe("Synced public API contract", func() {
	var cli *testutil.CLI
	var run func(...string) testutil.Envelope
	var raw func(string, string) map[string]any

	BeforeEach(func() {
		cli = testutil.NewCLI()
		DeferCleanup(cli.Cleanup)
		run = func(args ...string) testutil.Envelope {
			result := cli.Run(context.Background(), append(args, "-o", "json")...)
			result.ExpectSuccess()
			envelope := result.Envelope()
			Expect(envelope.Status).To(Equal("succeeded"))
			return envelope
		}
		raw = func(action, request string) map[string]any {
			data := run("api", "call", action, "--request", request).Data
			for data["Response"] != nil {
				data = data["Response"].(map[string]any)
			}
			Expect(data).NotTo(HaveKey("Error"))
			return data
		}
	})

	It("preserves ReadyTime and supports image volume selectors", func(ctx SpecContext) {
		rows := run("pre-cache-image-task", "list", "--max-results", "100").Data["PreCacheImageList"].([]any)
		var ready map[string]any
		for _, value := range rows {
			row := value.(map[string]any)
			if row["Status"] == "Success" && row["ReadyTime"] != nil {
				ready = row
				break
			}
		}
		Expect(ready).NotTo(BeNil(), "requires an existing successful image pre-cache task")
		id := ready["PreCacheImageId"].(string)
		filters, err := json.Marshal([]map[string]any{
			{"Name": "image", "Values": []string{ready["Image"].(string)}},
			{"Name": "image-digest", "Values": []string{ready["ImageDigest"].(string)}},
			{"Name": "status", "Values": []string{"Success"}},
		})
		Expect(err).NotTo(HaveOccurred())
		text := cli.Run(ctx, "pre-cache-image-task", "list", "--filters", string(filters), "-o", "text")
		text.ExpectSuccess()
		Expect(text.Stdout).To(ContainSubstring("READY TIME"))
		Expect(text.Stdout).To(ContainSubstring(id))
		Expect(text.Stdout).To(ContainSubstring(ready["ReadyTime"].(string)))
		for _, mode := range [][]string{nil, {"--pre-cache-type", "image"}} {
			data := run(append([]string{"pre-cache-image-task", "get", "--pre-cache-image-id", id}, mode...)...).Data
			Expect(data["ReadyTime"]).To(Equal(ready["ReadyTime"]))
			_, err := time.Parse(time.RFC3339Nano, data["ReadyTime"].(string))
			Expect(err).NotTo(HaveOccurred())
		}
		data := run("pre-cache-image-task", "get", ready["ImageDigest"].(string), "--image", ready["Image"].(string), "--image-registry-type", ready["ImageRegistryType"].(string), "--pre-cache-type", "image_volume").Data
		// A pending volume proves lookup support; it does not prove pre-warming completed.
		Expect(data["Status"]).NotTo(BeEmpty())
		// ReadyTime is optional even for Success; preserve and validate it when supplied.
		if readyAt, present := data["ReadyTime"]; present {
			stamp, ok := readyAt.(string)
			Expect(ok).To(BeTrue())
			_, err := time.Parse(time.RFC3339Nano, stamp)
			Expect(err).NotTo(HaveOccurred())
		}
		if rawID, present := data["PreCacheImageId"]; present {
			volumeID, ok := rawID.(string)
			Expect(ok).To(BeTrue())
			Expect(volumeID).To(HavePrefix("pcvol-"))
			byID := run("pre-cache-image-task", "get", "--pre-cache-image-id", volumeID, "--pre-cache-type", "image_volume").Data
			Expect(byID["PreCacheImageId"]).To(Equal(volumeID))
		}
		invalid := cli.Run(ctx, "pre-cache-image-task", "get", "--pre-cache-image-id", id, "--image", ready["Image"].(string), "-o", "json")
		invalid.ExpectExit(2)
		Expect(invalid.Envelope().Failure.Code).To(Equal("CONFLICTING_INPUTS"))
	})

	It("lists pre-cache tasks through filters and cursor pagination", func() {
		args := []string{"pre-cache-image-task", "list", "--max-results", "1", "--need-total-count"}
		first := run(args...).Data
		items := first["PreCacheImageList"].([]any)
		Expect(items).To(HaveLen(1))
		Expect(testutil.NumberField(first, "TotalCount")).To(BeNumerically(">", 1), "requires at least two existing image pre-cache resources")
		cursor := first["NextToken"].(string)
		Expect(cursor).NotTo(BeEmpty())
		second := run(append(args, "--next-token", cursor)...).Data
		nextItems := second["PreCacheImageList"].([]any)
		Expect(nextItems).To(HaveLen(1))
		Expect(nextItems[0].(map[string]any)["PreCacheImageId"]).NotTo(Equal(items[0].(map[string]any)["PreCacheImageId"]))
		Expect(second["TotalCount"]).To(Equal(first["TotalCount"]))

		By("matching a shorter image prefix with the ASCII letter case reversed")
		rows := run("pre-cache-image-task", "list", "--max-results", "100").Data["PreCacheImageList"].([]any)
		var prefix, nonPrefix, sourceID string
		for _, value := range rows {
			row := value.(map[string]any)
			image := []rune(row["Image"].(string))
			if len(image) < 2 {
				continue
			}
			candidate := string(image[:len(image)-1])
			flipped := strings.Map(func(r rune) rune {
				switch {
				case 'a' <= r && r <= 'z':
					return r - 'a' + 'A'
				case 'A' <= r && r <= 'Z':
					return r - 'A' + 'a'
				default:
					return r
				}
			}, candidate)
			suffix := string(image[1:])
			if flipped != candidate && !strings.HasPrefix(strings.ToLower(string(image)), strings.ToLower(suffix)) {
				prefix, nonPrefix, sourceID = flipped, suffix, row["PreCacheImageId"].(string)
				break
			}
		}
		Expect(sourceID).NotTo(BeEmpty(), "the first 100 tasks must include an image with an ASCII letter before its last character and a non-prefix substring")
		filters, err := json.Marshal([]map[string]any{{"Name": "image", "Values": []string{prefix}}})
		Expect(err).NotTo(HaveOccurred())
		wantPrefix := strings.ToLower(prefix)
		foundSource := false
		matched := 0
		nextToken := ""
		seenTokens := map[string]bool{}
		for {
			query := []string{"pre-cache-image-task", "list", "--filters", string(filters), "--max-results", "100"}
			if nextToken != "" {
				query = append(query, "--next-token", nextToken)
			}
			page := run(query...).Data
			filtered := page["PreCacheImageList"].([]any)
			matched += len(filtered)
			for _, value := range filtered {
				row := value.(map[string]any)
				Expect(strings.ToLower(row["Image"].(string))).To(HavePrefix(wantPrefix))
				if row["PreCacheImageId"] == sourceID {
					foundSource = true
				}
			}
			next, _ := page["NextToken"].(string)
			if next == "" {
				break
			}
			Expect(seenTokens[next]).To(BeFalse(), "image prefix pagination cursor repeated")
			seenTokens[next] = true
			nextToken = next
		}
		Expect(matched).To(BeNumerically(">", 0))
		Expect(foundSource).To(BeTrue(), "expected source task %s in image prefix results", sourceID)

		By("rejecting a non-prefix image substring for the same task ID")
		nonPrefixFilters, err := json.Marshal([]map[string]any{
			{"Name": "pre-cache-image-id", "Values": []string{sourceID}},
			{"Name": "image", "Values": []string{nonPrefix}},
		})
		Expect(err).NotTo(HaveOccurred())
		nonPrefixRows := run("pre-cache-image-task", "list", "--filters", string(nonPrefixFilters), "--max-results", "100").Data["PreCacheImageList"].([]any)
		Expect(nonPrefixRows).To(BeEmpty())

		fixture := items[0].(map[string]any)
		for _, selector := range []struct{ name, field string }{
			{"pre-cache-image-id", "PreCacheImageId"},
			{"image-registry-type", "ImageRegistryType"},
			{"source-type", "SourceType"},
		} {
			By("querying the service with the " + selector.name + " filter")
			value := fixture[selector.field].(string)
			Expect(value).NotTo(BeEmpty())
			filters, err := json.Marshal([]map[string]any{{"Name": selector.name, "Values": []string{value}}})
			Expect(err).NotTo(HaveOccurred())
			rows := run("pre-cache-image-task", "list", "--filters", string(filters), "--max-results", "100").Data["PreCacheImageList"].([]any)
			Expect(rows).NotTo(BeEmpty(), selector.name)
			for _, row := range rows {
				Expect(row.(map[string]any)[selector.field]).To(Equal(value), selector.name)
			}
			if selector.name == "pre-cache-image-id" {
				Expect(rows).To(HaveLen(1))
			}
		}
	})

	It("reads the pre-cache concurrency limit through quota overview", func() {
		data := raw("DescribeQuotaOverview", `{}`)
		account, ok := data["AccountQuotaOverview"].(map[string]any)
		Expect(ok).To(BeTrue(), "requires account quota visibility")
		quota, ok := account["Quota"].(map[string]any)
		Expect(ok).To(BeTrue(), "requires an account quota response")
		Expect(quota).To(HaveKey("PreCacheImageConcurrency"), "requires a quota fixture that returns the pre-cache concurrency limit")
		Expect(testutil.NumberField(quota, "PreCacheImageConcurrency")).To(BeNumerically(">=", 0))
	})

	It("browses marketplace versions and filters metadata without RecordId", func() {
		args := []string{"registry", "record", "version", "list", "--registry-id", "MARKETPLACE", "--limit", "100"}
		rows := run(args...).Data["VersionSet"].([]any)
		Expect(rows).NotTo(BeEmpty())
		var metadata map[string]any
		for _, value := range rows {
			row := value.(map[string]any)
			for _, key := range []string{"Name", "Description", "DescriptorType", "SupportedHarnessVersions", "Metadata"} {
				Expect(row).To(HaveKey(key))
			}
			if entries := row["Metadata"].([]any); len(entries) > 0 {
				metadata = entries[0].(map[string]any)
			}
		}
		Expect(metadata).NotTo(BeNil(), "requires a marketplace version with metadata")
		filters := []map[string]any{{"Name": "metadata." + metadata["Name"].(string), "Values": []string{metadata["Value"].(string)}}}
		encoded, err := json.Marshal(filters)
		Expect(err).NotTo(HaveOccurred())
		Expect(testutil.NumberField(run(append(args, "--filters", string(encoded))...).Data, "TotalCount")).To(BeNumerically(">", 0))
		filters[0]["Values"] = []string{fmt.Sprintf("agr-no-match-%d", time.Now().UnixNano())}
		encoded, err = json.Marshal(filters)
		Expect(err).NotTo(HaveOccurred())
		Expect(testutil.NumberField(run(append(args, "--filters", string(encoded))...).Data, "TotalCount")).To(Equal(0))
	})

	It("queries event center raw and aggregate results", func() {
		for _, mode := range []string{"Raw", "Aggregate"} {
			data := raw("DescribeEventCenterEvents", fmt.Sprintf(`{"Mode":%q,"Limit":2}`, mode))
			Expect(data["Mode"]).To(Equal(mode))
			Expect(data).To(HaveKey("Events"))
			Expect(testutil.NumberField(data, "TotalCount")).To(BeNumerically(">=", 0))
			for _, key := range []string{"StartTime", "EndTime"} {
				_, err := time.Parse(time.RFC3339Nano, data[key].(string))
				Expect(err).NotTo(HaveOccurred())
			}
		}
	})

	It("starts WAA instances with both modes and cleans up owned resources", func(ctx SpecContext) {
		source := os.Getenv("AGR_TEST_WAA_SOURCE_TOOL_ID")
		if source == "" {
			Skip("set AGR_TEST_WAA_SOURCE_TOOL_ID to an ACTIVE WAA tool; this test forks it")
		}
		cli.Timeout = 6 * time.Minute
		name := fmt.Sprintf("api-sync-e2e-%d", time.Now().UnixNano())
		tool := run("tool", "fork", source, "--tool-name", name, "--persistent=false", "--wait").Data["ToolId"].(string)
		DeferCleanup(func() {
			run("tool", "delete", tool, "--wait")
			missing := cli.Run(context.Background(), "tool", "get", tool, "-o", "json")
			Expect(missing.ExitCode).NotTo(Equal(0))
			Expect(missing.Envelope().Failure.Kind).To(Equal("not_found"))
		})
		for _, mode := range []string{"WAIT_UNTIL_HEALTHY", "DEFAULT"} {
			created := run("instance", "create", "--tool-id", tool, "--start-mode", mode, "--timeout", "5m", "--client-token", name+mode).Data
			instance := created["InstanceId"].(string)
			deleted := false
			DeferCleanup(func() {
				if !deleted {
					run("instance", "delete", instance, "--wait")
				}
			})
			Expect(created["Status"]).To(BeElementOf("STARTING", "RUNNING"))
			Expect(run("instance", "get", instance, "--wait").Data["Status"]).To(Equal("RUNNING"))
			run("instance", "delete", instance, "--wait")
			deleted = true
			observed := cli.Run(ctx, "instance", "get", instance, "-o", "json")
			if observed.ExitCode == 0 {
				Expect(observed.Envelope().Data["Status"]).To(Equal("STOPPED"))
			} else {
				Expect(observed.Envelope().Failure.Kind).To(Equal("not_found"))
			}
		}
	}, SpecTimeout(15*time.Minute))
})
