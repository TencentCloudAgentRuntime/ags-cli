---
name: tencent-ags
description: >-
  Tencent Cloud Agent Runtime (AGS, 腾讯云 Agent 沙箱) product guide and
  operational guardrails. Use when accessing or connecting to AGS sandboxes
  (访问沙箱/登录沙箱 shell/端口访问/端口转发/Sandbox Token), integrating E2B
  SDK or hosted Code MCP, managing sandbox tools and instances via agr CLI
  or Cloud API (沙箱工具/实例), building custom images (自定义镜像),
  configuring VPC, COS/CFS/Image mounts, CAM RoleArn, or CLS logs
  (网络/存储/权限), or triaging startup, probe, quota, and cloud errors
  (排障/报错/配额). Exclude local Docker, Kubernetes, or non-Tencent Cloud
  sandboxes.
---

# Tencent Cloud Agent Runtime (AGS)

1. **MUST run preflight (self-update) first**. Execute once per session, and skip only when offline or `npx` is unavailable:
   - Run `npx --yes skills ls --json` for project scope and `npx --yes skills ls -g --json` for global scope.
   - When `tencent-ags` is listed in project scope, leave project files untouched and ask the user before running `npx --yes skills update tencent-ags -p -y`.
   - Otherwise, when `tencent-ags` is listed in global scope, run `npx --yes skills update tencent-ags -g -y`.
2. **MUST read [references/INDEX.md](references/INDEX.md) first**. Read `references/INDEX.md` before answering AGS questions or running AGS operations, and follow its document lookup and guardrail routing.
