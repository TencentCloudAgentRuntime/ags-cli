# Failure triage and recovery

Run `agr explain <code> -o json` for individual cloud error definitions and exit codes. Use the steps below to classify failures and choose the recovery path.

## Step 1: Classify the failure layer

Inspect the JSON envelope (`Failure.Code`, `Failure.Kind`, `Failure.Retryable`, `Failure.Hint`, `Failure.Details`):

1. **Local CLI, credential, or transport failure** (`MISSING_CLOUD_CREDENTIALS`, `INVALID_CONFIG`, `ClientError.NetworkError`, `AuthFailure.SecretIdNotFound`, `AuthFailure.InvalidSecretId`, `AuthFailure.SignatureFailure`, or expired STS token):
   - Run `agr status -o json` and `agr doctor -o json` to verify region, credentials, STS refresh, proxy, or endpoint reachability.
2. **Cloud business failure** (all other dotted Tencent Cloud error codes):
   - Run `agr explain <code> -o json` and follow the matching branch below.
3. **Retry discipline**:
   - Retry only when `Failure.Retryable` is `true` (for example `RequestLimitExceeded.*`, `InternalError.*`, `ResourceUnavailable.Provider`). Use exponential backoff of 1s, 2s, and 4s for at most 3 attempts.
   - Keep the same `ClientToken` on creation retries. On `FailedOperation.RequestInProgress` or `FailedOperation.DuplicateRequest`, inspect existing resource state instead of rotating `ClientToken`.

## Step 2: Quota and subnet IP exhaustion

`LimitExceeded.*` (`LimitExceeded.CPU`, `LimitExceeded.Memory`, `LimitExceeded.SandboxInstance`, `LimitExceeded.PausedInstance`, `LimitExceeded.SandboxTool`, `LimitExceeded.APIKeyQuota`) and `ResourceInsufficient.SubnetIP` are capacity ceilings (`Retryable: false`). Do not retry them in a loop.

1. Check regional quota limits and live usage:
   ```bash
   agr api call DescribeQuotaOverview --request '{}' -o json
   ```
2. Audit active, paused, and leftover resources in the current region:
   ```bash
   agr instance list -o json
   agr instance list --filters '[{"Name":"Status","Values":["PAUSED"]}]' -o json
   agr tool list -o json
   ```
3. Confirm with the user before deleting idle instances or tools, or advise requesting a quota increase. For `ResourceInsufficient.SubnetIP`, release idle instances in that subnet or switch the tool to a subnet with available IPs.

## Step 3: Tool state, region, and immutable fields

- **`ResourceNotFound.SandboxTool` and `ResourceNotFound.SandboxInstance`**. Confirm `Region` in `agr status -o json` first. Tools and instances are regional and invisible from other regions.
- **`ResourceUnavailable.SandboxTool`**. Tool creation is asynchronous. Wait until `Status == "ACTIVE"` with `agr tool get <tool-id> -o json` or `agr tool create ... --wait` before starting instances.
- **`UnsupportedOperation.SandboxTool` and immutable-field updates**. `ToolName`, `ToolType`, `RoleArn`, COS/CFS `StorageMounts`, `MountPath`/`ReadOnly` on `Image` mounts, and unsupported in-place `NetworkMode` changes cannot be updated with `agr tool update`. Create a replacement tool via `agr tool create` or `agr tool fork` and migrate instances.
- **`ResourceInUse.SandboxTool`**. List and delete dependent instances first with `agr instance list --tool-id <tool-id> -o json` and `agr instance delete <instance-id> --yes --wait`, then run `agr tool delete <tool-id> --yes --wait`.

## Step 4: `StatusReason`, `StopReason`, and waiter failures

When `--wait` fails with `WAIT_FAILED` or `WAIT_PREEMPTED`, inspect `Failure.Details.StatusReason` (tools) or `Failure.Details.StopReason` (instances), or query `agr tool get <tool-id> -o json` and `agr instance get <instance-id> -o json`.

- **Asynchronous tool failure visibility**. A tool that enters `Status: "FAILED"` reports its root cause in `tool get` (`StatusReason`) even when `agr event list` is empty.
- **Image architecture, preheating, and startup failures**. On `STARTING_FAILED`, `FailedOperation.ContainerStart`, `FailedOperation.ImagePrepare`, `FailedOperation.ImagePull`, or `FailedOperation.PrecacheFailed`, verify that the container image targets `linux/amd64` with `docker manifest inspect <image>` or `docker image inspect <image> --format '{{.Os}}/{{.Architecture}}'`. ARM64 images fail during image preheating and container startup. Check registry region alignment, `RoleArn` pull permissions, and preheating task status with `agr pre-cache-image-task list -o json` or `agr pre-cache-image-task get --pre-cache-image-id <pre-cache-image-id> -o json`, then follow [custom-image.md](custom-image.md) for `envd`, `Command`, probe, and `agr instance debug` checks.
- **Instance `StopReason` values**:
  - `timeout` / `lifetime_expired`: Expected expiry. Pass a longer `--timeout` at creation or extend a running instance with `agr instance update <instance-id> --timeout <duration>`.
  - `manual`: Stopped by a caller.
  - `error`: Container startup or runtime crash. For custom images, debug with `agr instance debug --tool-id <tool-id> --timeout 30m -o json` (see [custom-image.md](custom-image.md)).
  - `system`: Platform reclamation or maintenance. Recreate the instance and save `RequestId` if it recurs.
- **Terminal states**. `STOPPED` and `STARTING_FAILED` instances cannot resume. Start a new instance after fixing the root cause.

## Step 5: Debug resource cleanup and support escalation

- Every `agr instance debug` call creates both a temporary debug tool and a debug instance. Record both IDs and remove them in order when finished:
  ```bash
  agr instance delete <debug-instance-id> --yes --wait
  agr tool delete <debug-tool-id> --yes --wait
  ```
- When escalating persistent `InternalError.*` or `FailedOperation.Timeout` failures to Tencent Cloud support, attach `RequestId`, region, `ToolId`, `InstanceId`, `Status`, `StatusReason` or `StopReason`, and the exact `Failure.Code` and `Failure.Message`.
