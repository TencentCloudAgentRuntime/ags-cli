# Networking, Storage Mounts, IAM, and CLS Logging

Run `agr schema tool.create -o json` and `agr schema instance.create -o json` for exact JSON field shapes; fetch `https://dl.tencentags.com/agr-docs/zh/llms.txt` for cross-cloud VPC, CAM, COS, CFS, and CLS walkthroughs.

## VPC Networking and Immutability

- **Choose egress mode deliberately**: `SANDBOX` (isolated, no external or VPC egress), `PUBLIC` (internet egress), or `VPC` (private VPC egress). Omit `VpcConfig` completely in `PUBLIC` and `SANDBOX` modes.
- **VPC single-subnet rule**: in `VPC` mode, supply `VpcConfig.SubnetIds` and `VpcConfig.SecurityGroupIds` together in the same request, and provide **exactly one** subnet ID in `SubnetIds`. VPC ID is inferred from the subnet; do not supply `VpcId`. Verify the subnet has free IP addresses and security group rules permit required traffic.
- **Immutability boundaries**:
  - Running instances cannot switch `NetworkMode` in place (`agr instance update` only updates `--timeout` and `--metadata`). Start new instances after changing tool networking.
  - `ToolName`, `ToolType`, and `RoleArn` cannot be changed in place via `agr tool update`; when changing immutable settings or when a tool rejects an in-place `NetworkMode` change, create a replacement tool with `agr tool create` or `agr tool fork` and migrate traffic.
- **`NetworkMode` vs `--auth-mode`**: `NetworkMode` controls outbound traffic; instance `--auth-mode` (`DEFAULT`, `TOKEN`, `PUBLIC`, `NONE`) independently controls inbound port authentication.

## CAM Service Role and `RoleArn`

- AGS relies on the service-linked role `AGS_QCSLinkedRoleInSandboxTool` for platform resource bindings and on a tool-level CAM `RoleArn` (`qcs::cam::uin/<owner-uin>:roleName/<role-name>`, trusted by the `ags` service) whenever a sandbox accesses account-owned resources.
- Supply `RoleArn` whenever a tool uses any of:
  - COS `StorageMounts`
  - Non-`system` `Image` storage mounts (or `agr instance debug`, which injects an image mount)
  - Private `enterprise` or `personal` container registries
  - CLS log delivery (`LogConfiguration.CLSConfig`)
- Attach least-privilege CAM policies scoped to the specific COS bucket, TCR repository, or CLS topic in the target region.

## Storage Mounts (COS, CFS, and Image)

- **Two-layer inheritance**:
  - Tool-level `StorageMounts` declares the storage backend, `Name`, default `MountPath`, and default `ReadOnly` (at most 10 mounts per tool and 10 resolved mounts per instance).
  - Instance-level `MountOptions` only references an existing `StorageMount.Name` on the tool to override `MountPath`, append a relative `SubPath` (for per-session isolation), or tighten `ReadOnly` from `false` to `true`. Instances can never relax a tool-level `ReadOnly: true` mount back to writable.
  - When referencing the same `StorageMount.Name` multiple times in `MountOptions`, give every entry an explicit unique `MountPath` and distinct relative `SubPath`.
- **Path rules**: `MountPath` must be absolute without `//`, `.`, or `..`. Root `/`, system paths (`/bin`, `/etc`, `/tmp`, `/usr`, `/var`), and bare `/home`, `/data`, `/workspace`, `/mnt` are rejected—mount subdirectories such as `/workspace/data` or `/mnt/assets`. `SubPath` must be relative (no leading `/`, `.`, `..`, or `//`).
- **Backend-specific traps**:
  - **COS**: requires `RoleArn`; writes persist directly to the bucket path.
  - **CFS**: binds via a PrivateLink endpoint service created automatically on first attachment. Keep that endpoint service intact while tools use the CFS filesystem, ensure the configured CFS `Path` exists, and remove external consumers of that endpoint before deleting the last referencing tool.
  - **Image**: requires a tag or digest (and `RoleArn` for non-`system` images); treat as read-only seed data—in-sandbox writes are never written back to the registry.
- **Updating mounts**: `agr tool update` only updates `Reference`, `ImageRegistryType`, and `SubPath` on existing `Image` mounts and rejects changes to `MountPath`, `ReadOnly`, or COS/CFS mount definitions. Create a new tool to change default mounts.

## CLS Log Delivery

- `LogConfiguration.CLSConfig` is supported only on `ToolType: custom` and is rejected when `NetworkMode` is `SANDBOX` (the log shipper requires `PUBLIC` or `VPC` egress).
- Grant the tool's `RoleArn` CLS `pushLog` permissions on the `TopicId` in the same region. On `AuthFailure.CLSPushLog`, verify the role's CLS policy and topic region via `agr explain AuthFailure.CLSPushLog` instead of running `agr doctor`.
- Main container stdout/stderr is collected automatically once CLS is enabled; `LogSources.Files` only accepts flat file paths directly under `/logs/` (no subdirectories, max 10 files).

## Deletion Boundaries

- `agr tool delete` fails with `ResourceInUse.SandboxTool` while active instances still reference the tool. List and remove them first (`agr instance list --tool-id <tool-id> -o json`, then `agr instance delete <instance-id> --wait`, then `agr tool delete <tool-id> --wait`).
- Deleting an instance or a tool **never** deletes underlying COS objects, CFS filesystem data, CLS topics, or container registry images; clean up external cloud storage separately if data retention is no longer desired.
