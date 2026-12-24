# AGS Reference Index

Read the single file whose trigger matches the current task; fetch `https://dl.tencentags.com/agr-docs/zh/llms.txt` for full official guides or cross-cloud walkthroughs.

- [custom-image.md](custom-image.md) — Custom container images, TCR/CCR registry auth, `envd`, `RoleArn`, `Probe.SuccessThreshold=1`, and `agr instance debug`. Use when building or debugging `ToolType: custom` images, startup exits, health-probe failures, or private registry pulls; exclude built-in tool types without custom containers.
- [network-storage-iam.md](network-storage-iam.md) — VPC single-subnet networking, CAM `AGS_QCSLinkedRoleInSandboxTool`, COS/CFS/Image storage mounts, and CLS logging. Use when configuring `NetworkConfiguration`, `StorageMounts`, `MountOptions`, `LogConfiguration`, or tool-vs-data deletion boundaries; exclude custom image entrypoints or probes.
- [triage.md](triage.md) — Failure triage for quotas, subnet IPs, tool states, `StatusReason`/`StopReason`, and debug cleanup. Use when commands fail with `LimitExceeded.*`, `ResourceInsufficient.SubnetIP`, `ResourceUnavailable.*`, `ResourceInUse.*`, `WAIT_FAILED`, or stale tool/instance state; exclude first-time SDK setup.
- [e2b-sdk.md](e2b-sdk.md) — E2B Python/JS SDK and hosted Code MCP integration with `AGS API Key` and regional domains. Use when connecting application code, Cursor, or Claude Desktop via `E2B_DOMAIN`/`E2B_API_KEY` or `mcp.<region>.tencentags.com`; exclude CAM control-plane operations managed by `agr`.
