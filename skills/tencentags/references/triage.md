# Failure Triage and Recovery

Use `agr explain <code> -o json` for individual error definitions and exit codes; use this decision tree to choose the right recovery path without blind retries or misdirected diagnostics.

## Step 1: Classify the Failure Layer

Inspect the JSON envelope (`Failure.Code`, `Failure.Kind`, `Failure.Retryable`, `Failure.Hint`, `Failure.Details`):

1. **Local CLI, credential, or transport failure** (`MISSING_CLOUD_CREDENTIALS`, `INVALID_CONFIG`, `ClientError.NetworkError`, `AuthFailure.SecretIdNotFound`, `AuthFailure.InvalidSecretId`, `AuthFailure.SignatureFailure`, or expired STS token):
   - Run `agr status -o json` and `agr doctor -o json` to verify region, credentials, STS refresh, proxy, or endpoint reachability.
2. **Cloud business failure** (all other dotted Tencent Cloud error codes):
   - Run `agr explain <code> -o json` and follow the branch below. Do not run `agr doctor` for quota, image, mount, tool-state, or CAM-role failures.
3. **Retry discipline**:
   - Retry **only** when `Failure.Retryable` is `true` (for example `RequestLimitExceeded.*`, `InternalError.*`, `ResourceUnavailable.Provider`): use exponential backoff (1s, 2s, 4s; max 3 attempts).
   - Keep the same `ClientToken` on creation retries. On `FailedOperation.RequestInProgress` or `FailedOperation.DuplicateRequest`, inspect the existing resource state rather than rotating `ClientToken`.

## Step 2: Quota and Subnet IP Exhaustion (Non-Retryable)

`LimitExceeded.*` (`LimitExceeded.CPU`, `LimitExceeded.Memory`, `LimitExceeded.SandboxInstance`, `LimitExceeded.PausedInstance`, `LimitExceeded.SandboxTool`, `LimitExceeded.APIKeyQuota`) and `ResourceInsufficient.SubnetIP` are capacity ceilings (`Retryable: false`). Never retry them in a loop.

1. Check regional quota limits and live consumption:
   ```bash
   agr api call DescribeQuotaOverview --request '{}' -o json
   ```
2. Audit active, paused, and leaked resources in the current region:
   ```bash
   agr instance list -o json
   agr instance list --filters '[{"Name":"Status","Values":["PAUSED"]}]' -o json
   agr tool list -o json
   ```
3. Confirm with the user before deleting idle or leaked instances/tools, or advise requesting a quota increase. For `ResourceInsufficient.SubnetIP`, release idle instances in that subnet or switch the tool to a subnet with available IP addresses.

## Step 3: Tool State, Region, and Immutable-Field Mismatches

- **`ResourceNotFound.SandboxTool` / `ResourceNotFound.SandboxInstance`**: confirm `Region` in `agr status -o json` first—tools and instances are regional and invisible from another region.
- **`ResourceUnavailable.SandboxTool`**: tool creation is asynchronous; wait until `Status == "ACTIVE"` (`agr tool get <tool-id> -o json` or `agr tool create ... --wait`) before starting instances.
- **`UnsupportedOperation.SandboxTool` / immutable-field updates**: `ToolName`, `ToolType`, `RoleArn`, and non-image `StorageMounts` cannot be changed with `agr tool update`. Create a replacement tool via `agr tool create` or `agr tool fork` and migrate instances.
- **`ResourceInUse.SandboxTool`**: stop dependent instances first (`agr instance list --tool-id <tool-id> -o json` → `agr instance delete <instance-id> --wait --ignore-not-found`) before running `agr tool delete <tool-id> --wait`.

## Step 4: Interpret `StatusReason`, `StopReason`, and Waiter Failures

When `--wait` fails with `WAIT_FAILED` or `WAIT_PREEMPTED`, read `Failure.Details.StatusReason` (tools) or `Failure.Details.StopReason` (instances), or query directly with `agr tool get <tool-id> -o json` / `agr instance get <instance-id> -o json`.

- **Async tool failure visibility**: a newly created tool that transitions to `Status: "FAILED"` reports its root cause in `tool get` (`StatusReason`) even when `agr event list` returns no entries.
- **Instance `StopReason` branches**:
  - `timeout` / `lifetime_expired`: expected expiry—pass a longer `--timeout` at creation or extend a running instance with `agr instance update <instance-id> --timeout <duration>`.
  - `manual`: explicitly stopped by a caller.
  - `error`: container startup or runtime crash—for custom images, switch to `agr instance debug` (see [custom-image.md](custom-image.md)).
  - `system`: platform reclamation or maintenance—recreate the instance and save `RequestId` if it recurs.
- **Terminal states**: `STOPPED` and `STARTING_FAILED` instances cannot be resumed; start a new instance after fixing the underlying cause.

## Step 5: Debug Resource Cleanup and Support Escalation

- Every `agr instance debug` invocation creates **both** a temporary debug tool and a debug instance. Record both IDs and remove them in order when finished:
  ```bash
  agr instance delete <debug-instance-id> --wait --ignore-not-found
  agr tool delete <debug-tool-id> --wait
  ```
- When escalating persistent `InternalError.*` or `FailedOperation.Timeout` failures to Tencent Cloud support, attach: `RequestId`, region, `ToolId`, `InstanceId`, `Status`, `StatusReason` or `StopReason`, and the exact `Failure.Code` and `Failure.Message`.
