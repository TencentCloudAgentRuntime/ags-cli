# AGS knowledge index

## Mandatory retrieval

- **MUST fetch official docs first**. Run `curl -fsSL https://dl.tencentags.com/agr-docs/zh/llms.txt`, select the relevant `.md` pages, and read them as the authoritative source before answering or designing integrations. Use `https://dl.tencentags.com/agr-docs/zh/llms-full.txt` to search for specific fields. Skip only when offline.
- **Embedded document images**. When fetching `qcloudimg.tencent-cloud.cn` image links from official docs with `curl`, pass `-A "Mozilla/5.0"` because the image CDN rejects the default `curl` User-Agent with HTTP 403.
- **Runnable templates**. Browse `https://github.com/TencentCloudAgentRuntime/ags-cookbook` for complete sample projects.

## Core invariants

- **Access paths and credentials**. Choose the access method that fits the caller and keep the three credential layers separate:
  - Direct HTTP/WSS port URLs use an instance-scoped Sandbox Token.
  - E2B SDK (v2.0+) and hosted Code MCP use an account-level AGS API Key.
  - `agr` CLI, local stdio MCP, and Tencent Cloud API/Console use Tencent Cloud CAM AK/SK (with optional STS token).
- **CLI checks and live contracts**. When using `agr`, check `command -v agr`, `agr update -o json`, and `agr status -o json`. If an update is available, advise upgrading through `install.sh` or Homebrew. Verify flags, selectors, request schemas, and error semantics with `agr <command> --help`, `agr schema <dotted-command> -o json` (for example `agr schema tool.create -o json`), `agr <command> --generate-skeleton`, and `agr explain <code> -o json` before emitting CLI commands.
- **Operational safety**. Apply these rules on every mutation:
  - Pass `--wait` on asynchronous mutations and set an explicit `--timeout` on temporary instances.
  - Delete temporary and debug resources when finished.
  - Manage CLI configuration and state files under `~/.agr/` through `agr` commands. Do not edit them by hand.
  - Keep credentials out of logs and commits, and ask the user before deleting persistent resources or changing production.

## Local guardrails

You **MUST** read every matching guardrail file below alongside official docs before answering or running commands. These files cover current CLI contracts, SDK overrides, and production constraints:

- [access-and-sdk.md](access-and-sdk.md): Interactive shell (`agr instance login`, `agr instance exec`), port forwarding (`agr instance proxy`), direct HTTP/WSS port URLs and Sandbox Token, E2B SDK v2.0+, AGS API Key lifecycle, hosted Code MCP, and local stdio `agr mcp serve`.
- [custom-image.md](custom-image.md): Building and debugging custom container images (`linux/amd64`, `envd`, entrypoint, TCR/CCR registry authentication, `RoleArn`, `Probe.SuccessThreshold=1`, preheating, and `agr instance debug`).
- [network-storage-iam.md](network-storage-iam.md): VPC single-subnet networking, CAM `AGS_QCSLinkedRoleInSandboxTool` and `RoleArn`, COS/CFS/Image storage mounts and immutability, CLS logging, and deletion boundaries.
- [triage.md](triage.md): Evidence-first failure diagnosis by inspecting the failing task or resource record first, image architecture and preheating failures, capacity ceilings, and retry rules.
