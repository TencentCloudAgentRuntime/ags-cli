# Failure triage and recovery

## Step 1: Inspect the failing record first

Open every failure diagnosis by showing how to inspect the actual failing task or resource record before listing likely causes. Real root causes live on the resource or task record, where detailed status and failure messages appear. Pass `-o json` with `agr` so CLI output preserves all diagnostic fields, and query `agr schema <dotted-command> -o json` or `agr <command> --help` to confirm live selectors, filters, and output structure.

- **Image preheating failure**. Inspect the preheating task record first in the AGS Console or via CLI. Run `agr pre-cache-image-task list -o json` to locate the task, then check `agr pre-cache-image-task get --help` for selectors and query the task with `-o json`, because list summaries and text output omit failure details.
- **Sandbox tool failure**. Inspect the tool record first (`agr tool get <tool-id> -o json` or Console tool details). Tool creation is asynchronous, and a `FAILED` tool reports its root cause on the tool record even when `agr event list` is empty.
- **Sandbox instance failure**. Inspect the instance record first (`agr instance get <instance-id> -o json` or Console instance details) for lifecycle state and failure or stop reasons. `STOPPED` and `STARTING_FAILED` instances are terminal and cannot resume.
- **Cloud API or CLI error code**. Inspect the JSON error envelope (code, kind, retryability, details, and `RequestId`) and run `agr explain <code> -o json` before retrying or changing configuration.
- **Local CLI, credentials, or connectivity**. Run `agr status -o json` and `agr doctor -o json` to verify region, credentials, STS refresh, proxy, or endpoint reachability.

## Step 2: Branch by failure class

After stating how to inspect the record, present the matching likely causes and actions:

- **Image preparation, preheating, and startup failures** (`STARTING_FAILED`, container start or probe failures, image pull, prepare, or preheating failures):
  - Verify the container image targets `linux/amd64` with `docker manifest inspect <image>` or `docker image inspect <image> --format '{{.Os}}/{{.Architecture}}'`. ARM64 images fail during image preheating and container startup.
  - Verify image tag or digest validity, same-region registry alignment, `ImageRegistryType`, and `RoleArn` pull permissions (`AuthFailure.Registry`).
  - For `envd`, `Command`/`Args`, health probes, no-shell images, and cloud stderr reproduction with `agr instance debug --tool-id <tool-id> --timeout 30m -o json`, follow [custom-image.md](custom-image.md).
- **Capacity ceilings (do not retry in a loop)** (`LimitExceeded.*`, `ResourceInsufficient.SubnetIP`):
  - Check live regional limits and usage with `agr api call DescribeQuotaOverview --request '{}' -o json`, then audit active, paused, and leftover resources (`agr instance list -o json`, `agr tool list -o json`).
  - Confirm with the user before deleting idle resources, advise requesting a quota increase, or switch to a subnet with available IPs.
- **State, region, and resource constraints**:
  - `ResourceNotFound.*`: Confirm the active region in `agr status -o json`. Tools and instances are regional.
  - `ResourceUnavailable.SandboxTool`: Wait until the tool reaches `ACTIVE` (`agr tool create ... --wait` or `agr tool get <tool-id> -o json`) before starting instances.
  - `UnsupportedOperation.SandboxTool` and `ResourceInUse.SandboxTool`: Follow immutability, replacement migration, and dependent-instance deletion order in [network-storage-iam.md](network-storage-iam.md).
  - Instance timeout expiry: Extend a running instance with `agr instance update <instance-id> --timeout <duration>` or pass a longer `--timeout` at creation.
- **Retry discipline and idempotency**:
  - Retry only when the error reports retryable (for example `RequestLimitExceeded.*`, `InternalError.*`, `ResourceUnavailable.Provider`). Use exponential backoff of 1s, 2s, and 4s for at most 3 attempts.
  - Keep the same `ClientToken` on creation retries. On `FailedOperation.RequestInProgress` or `FailedOperation.DuplicateRequest`, inspect existing resource state instead of rotating `ClientToken`.
- **Support escalation**:
  - For persistent platform failures (`InternalError.*`, `FailedOperation.Timeout`), collect `RequestId`, region, resource or task ID, the JSON status and reason fields from the inspected record, and the full error code and message.
