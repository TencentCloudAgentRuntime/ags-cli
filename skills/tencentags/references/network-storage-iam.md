# Networking, storage mounts, IAM, and CLS logging

Run `agr schema tool.create -o json` and `agr schema instance.create -o json` for exact JSON fields. Fetch `https://dl.tencentags.com/agr-docs/zh/llms.txt` for cross-cloud VPC, CAM, COS, CFS, and CLS walkthroughs.

## VPC networking and immutability

- **Egress modes**. Choose `SANDBOX` (no external or VPC egress), `PUBLIC` (internet egress), or `VPC` (private VPC egress). Omit `VpcConfig` in `PUBLIC` and `SANDBOX` modes.
- **VPC single-subnet rule**. In `VPC` mode, supply `VpcConfig.SubnetIds` and `VpcConfig.SecurityGroupIds` together, with **one** subnet ID in `SubnetIds`. AGS infers the VPC ID from the subnet; omit `VpcId`. Confirm the subnet has free IP addresses and security group rules allow required traffic.
- **Immutability boundaries**:
  - Running instances keep their `NetworkMode` for life. `agr instance update` changes only `--timeout` and `--metadata`. Create new instances after changing tool networking.
  - `ToolName`, `ToolType`, and `RoleArn` are immutable in `agr tool update`. To change immutable settings or when a tool rejects an in-place `NetworkMode` change, create a replacement tool with `agr tool create` or `agr tool fork` and migrate traffic.
- **Outbound egress and inbound authentication**. `NetworkMode` controls outbound traffic. Instance `--auth-mode` (`DEFAULT`, `TOKEN`, `PUBLIC`, `NONE`) independently controls inbound port authentication.

## CAM service role and `RoleArn`

- AGS uses the service-linked role `AGS_QCSLinkedRoleInSandboxTool` for platform resource bindings and a tool-level CAM `RoleArn` (`qcs::cam::uin/<owner-uin>:roleName/<role-name>`, trusted by the `ags` service) whenever a sandbox accesses account-owned resources.
- Supply `RoleArn` for any tool that uses:
  - COS `StorageMounts`
  - Private or non-allowlisted `Image` storage mounts (including `agr instance debug`, which injects an image mount)
  - Private `enterprise` or `personal` container registries
  - CLS log delivery (`LogConfiguration.CLSConfig`)
- In the CLI, `agr tool create --storage-mounts` enforces `--role-arn` for all storage mount backends.
- Scope CAM policies to the specific COS bucket, TCR repository, or CLS topic in the target region.

## Storage mounts (COS, CFS, and Image)

- **Two-layer inheritance**:
  - Tool-level `StorageMounts` declares the backend, `Name`, default `MountPath`, and default `ReadOnly` (at most 10 mounts per tool and 10 resolved mounts per instance).
  - Instance-level `MountOptions` references an existing `StorageMount.Name` on the tool to override `MountPath`, append a relative `SubPath` for per-session isolation, or tighten `ReadOnly` from `false` to `true`. A tool-level `ReadOnly: true` mount stays read-only on all instances.
  - When referencing the same `StorageMount.Name` multiple times in `MountOptions`, give each entry a unique `MountPath` and distinct relative `SubPath`.
- **Path rules**. `MountPath` must be absolute without `//`, `.`, or `..`, and must not target `/` or system paths (`/bin`, `/etc`, `/tmp`, `/usr`, `/var`); prefer dedicated subdirectories such as `/workspace/data` or `/mnt/assets`. Instance-level `MountOptions[].SubPath` must be relative without a leading `/`, `.`, `..`, or `//`. Tool-level `StorageSource.Image.SubPath` specifies a path inside the image, such as `/usr/bin/envd` or `/usr/bin`.
- **Backend rules**:
  - **COS**. COS mounts require `RoleArn`. Writes persist directly to the bucket path.
  - **CFS**. CFS mounts bind through a PrivateLink endpoint service created automatically on first attachment. Ensure the configured CFS `Path` exists and keep that endpoint service intact while tools use the filesystem. Remove any external consumers of that endpoint before deleting the last referencing tool.
  - **Image**. Image mounts require a tag or digest, plus `RoleArn` for private or non-allowlisted images. In-sandbox writes stay local to the instance and do not write back to the registry.
- **Mount updates**. `agr tool update` updates only `Reference`, `ImageRegistryType`, and `SubPath` on existing `Image` mounts, and rejects changes to `MountPath`, `ReadOnly`, or COS/CFS mount definitions. Create a new tool to change default mounts.

## CLS log delivery

- `LogConfiguration.CLSConfig` applies only to `ToolType: custom` and requires `PUBLIC` or `VPC` `NetworkMode` (rejected in `SANDBOX` mode).
- Grant the tool's `RoleArn` CLS `pushLog` permission on the `TopicId` in the same region. On `AuthFailure.CLSPushLog`, check `agr explain AuthFailure.CLSPushLog -o json` and verify the role's CLS policy and topic region.
- Main container stdout and stderr are collected automatically once CLS is enabled. `LogSources.Files` accepts only flat file paths directly under `/logs/` (no subdirectories, at most 10 files).

## Deletion boundaries

- `agr tool delete` fails with `ResourceInUse.SandboxTool` while active instances reference the tool. List and remove dependent instances first with `agr instance list --tool-id <tool-id> -o json` and `agr instance delete <instance-id> --yes --wait`, then run `agr tool delete <tool-id> --yes --wait`.
- Deleting an instance or tool preserves underlying COS objects, CFS filesystem data, CLS topics, and container registry images. Clean up external cloud storage separately if data is no longer needed.
