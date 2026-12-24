---
name: tencentags
description: >-
  Tencent Cloud Agent Runtime (AGS, 腾讯云 Agent 沙箱) workflow for agr CLI,
  E2B SDK, and Code MCP. Use when creating or updating sandbox tools and
  instances (沙箱工具/实例), building custom images (自定义镜像), configuring
  VPC, COS/CFS/Image storage mounts, CAM RoleArn, or CLS logs (网络/存储/权限),
  triaging startup, probe, quota, or cloud error codes (排障/报错/配额), or
  integrating E2B SDK and Code MCP. Exclude local Docker, Kubernetes, or
  non-Tencent Cloud sandboxes.
---

# Tencent Cloud Agent Runtime (AGS)

## Workflow

1. **Preflight** (at most once per session; run in parallel with a short timeout and skip silently if offline or `npx` is absent):
   - Run `npx --yes skills check tencentags --json`:
     - When `status == "outdated"` and `scope == "global"`, run `npx --yes skills update tencentags -g -y` automatically.
     - When `scope == "project"`, keep project files untouched and ask the user to confirm `npx --yes skills update tencentags -p -y`.
   - Verify `command -v agr`, then run `agr update -o json` and `agr status -o json`:
     - When a newer `agr` release exists, remind the user to upgrade via `install.sh` or Homebrew and keep the installed binary unchanged.
     - Confirm the active region and CAM credentials from `agr status -o json`.
   - Done when region, credentials, and skill/CLI versions are known or offline checks are skipped.

2. **Inspect live contract before mutating**:
   - Before writing unfamiliar flags or JSON payloads, run `agr schema <command> -o json` or `agr <command> --generate-skeleton`.
   - Done when every target flag, JSON field, and enum matches the live schema.

3. **Verify terminal state and clean up**:
   - Pass `--wait` on asynchronous mutations to confirm terminal state.
   - Delete temporary instances and debug tools after one-off tasks finish.
   - Done when target resources reach their expected terminal state and no temporary resources remain.

## Invariants

- **Three auth layers**:
  - CAM AK/SK (+ optional STS token) for `agr` control-plane commands, including calls through the local stdio MCP server (`agr mcp serve --read-only` for queries).
  - `AGS API Key` for E2B SDK and hosted Code MCP clients.
  - Short-lived `Sandbox Token` for instance data-plane access.
- **Secrets and blast radius**: keep credentials out of logs, output, and commits; confirm with the user before deleting persistent resources or changing production; pass an explicit `--timeout` on temporary instances.
- **Filesystem boundaries**: keep Skill files read-only outside global `npx --yes skills update tencentags -g -y` (leave project-level Skill directories untouched for user confirmation), and keep `~/.agr/` strictly owned by `agr` without writing files there.
- **Honest error triage**: read `Failure.Code`, `Retryable`, and `Hint` first; run `agr explain <code>` for cloud business errors, and reserve `agr doctor` for local credential or network checks.

## References

- **Production guardrails and triage**: Read [references/INDEX.md](references/INDEX.md) first, then load only the matching reference file.
- **Official docs and cross-cloud guides**: Fetch `https://dl.tencentags.com/agr-docs/zh/llms.txt` to select and read target `.md` pages (use `https://dl.tencentags.com/agr-docs/zh/llms-full.txt` when searching for obscure fields).
- **Full sample projects**: Browse `https://github.com/TencentCloudAgentRuntime/ags-cookbook` for complete templates and runnable integrations.
