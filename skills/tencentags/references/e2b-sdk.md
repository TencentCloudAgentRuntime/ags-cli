# E2B SDK and Hosted Code MCP Integration

Fetch `https://dl.tencentags.com/agr-docs/zh/llms.txt` for language-specific SDK tutorials (Python/JS, Browser, Mobile, OSWorld, GPU) and `https://github.com/TencentCloudAgentRuntime/ags-cookbook` for runnable sample projects.

## Responsibility and Credential Boundaries

- **Use `agr` CLI (Tencent Cloud CAM AK/SK + optional STS token)** for control-plane administration: creating and updating sandbox tools, managing API keys, inspecting quotas, and running `agr instance debug`.
- **Use E2B SDK (v2.0+) or hosted Code MCP (`AGS API Key`)** for application-level sandbox sessions: creating, connecting to, and killing sandboxes, running code or shell commands, and transferring files.
- **Keep the three credentials strictly separated**: never pass CAM `SecretId`/`SecretKey` as `E2B_API_KEY`, never pass an `AGS API Key` to `agr` control-plane commands, and do not confuse account-level `AGS API Key` with single-instance short-lived `Sandbox Token`.

## `AGS API Key` Lifecycle Traps

- **One-time plaintext visibility**: `agr apikey create --name <name> -o json` returns the plaintext `APIKey` **only once**; later `agr apikey list -o json` calls only return `MaskedKey`. Persist the key immediately to a secrets manager or ignored `.env` file and never log or commit it.
- **No standalone verify subcommand**: `agr` does not provide a dedicated key-verification command. Confirm the key shows `API_KEY_STATUS_ACTIVE` in `agr apikey list -o json` and validate it with a real E2B SDK or MCP request.
- **Per-sub-account quota and revocation**: API key quotas apply per `SubAccountUin` (`LimitExceeded.APIKeyQuota`). Delete unused or compromised keys immediately with `agr apikey delete <key-id>`.

## E2B Python / JS SDK Gotchas

- **SDK version**: use E2B SDK **v2.0 or newer** (for example `e2b-code-interpreter` or `e2b`).
- **Bare regional domain (no scheme)**: set `E2B_DOMAIN=<region>.tencentags.com` (for example `ap-guangzhou.tencentags.com`) **without** `https://` or trailing paths.
- **Required settings**: set `E2B_API_KEY=<ags-api-key>` and pass an existing active AGS tool name as `template` (for example `code-interpreter-v1`).
- **Always release instances**: call `sandbox.kill()` (or use a context manager) before exiting so short-lived runs do not leak instances against account quotas.
- **Instance storage mount overrides (`x-mounts`)**: E2B SDK does not expose a native `MountOptions` parameter; AGS reads overrides from `metadata["x-mounts"]` as a JSON string whose keys use **camelCase** (`name`, `mountPath`, `readOnly`, `subPath`), whereas `agr` / Cloud API `MountOptions` uses PascalCase.

## Hosted Code MCP (Cursor / Claude Desktop)

AGS hosts a managed remote HTTP MCP endpoint—no self-hosted server is needed, and plain HTTP is disabled:

- **Endpoint**: `https://mcp.<region>.tencentags.com/code?toolname=<tool-name>&mode=<auto|manual>`
- **Authentication**: send `X-API-KEY: <ags-api-key>` in request headers; only fall back to the `api_key` URL query parameter when a client cannot attach custom headers.
- **Session modes**:
  - `mode=auto` (default): exposes 6 tools (`run_code`, `run_command`, `write_file`, `read_file`, `get_sandbox`, `set_sandbox_timeout`), auto-creating one sandbox on first call and cleaning it up when the session ends.
  - `mode=manual`: exposes 7 tools (replaces `get_sandbox` with `create_sandbox` and `delete_sandbox`; all other calls require `sandbox_id`) for workflows that control instance lifetime explicitly.
- **Session recovery**: if the client receives `SESSION_NOT_FOUND`, re-initialize the MCP connection to establish a fresh session, and in `manual` mode always call `delete_sandbox` once finished.
