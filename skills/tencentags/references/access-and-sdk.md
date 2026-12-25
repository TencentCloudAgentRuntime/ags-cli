# Sandbox access, shell login, ports, SDK, and MCP

Fetch `https://dl.tencentags.com/agr-docs/zh/llms.txt` for full guides on port routing (`132313`), Sandbox Token (`132406`), Browser/Mobile/Desktop/GPU sandboxes, elastic deployments, and language SDK tutorials. Browse `https://github.com/TencentCloudAgentRuntime/ags-cookbook` for runnable samples.

## Access methods

- **Interactive CLI and local operations (CAM AK/SK)**:
  - Interactive PTY shell: `agr instance login <instance-id>`. It defaults to `user`, and you can pass `--user root` when needed. On minimal images, both `agr instance login` and `agr instance exec` fall back from implicit `user` to `root` and from `/bin/bash` to `/bin/sh`, while explicit `--user` is preserved.
  - One-shot command or code: `agr instance exec <instance-id> -- <command...>` or `agr instance code run <instance-id> -c "print('hello')"`. When using `--create-temp-instance --tool-name <tool-name>`, omit `<instance-id>` (for example `agr instance exec --create-temp-instance --tool-name <tool-name> -- <command...>`).
  - File transfer: `agr instance file upload <instance-id> <local-path> <remote-path>` and `agr instance file download <instance-id> <remote-path> <local-path>`.
  - Local port forward: `agr instance proxy <instance-id> <local-port>:<remote-port>`. This binds an instance port to localhost.
  - Custom image with broken or missing `envd`: `agr instance debug --tool-id <tool-id> --timeout 30m -o json` (see [custom-image.md](custom-image.md)).
- **Direct HTTP/WSS port access (Sandbox Token and `--auth-mode`)**:
  - Platform Host URL for any listening port `1-65535`: `https://{port}-{sandbox-id}.{region}.tencentags.com`. It supports HTTPS and WSS, with routing priority `Host`, `Header`, `Cookie`, then `Path`.
  - Authentication follows instance `--auth-mode` (`DEFAULT`, `TOKEN`, `PUBLIC`, or `NONE`). Mint an instance-scoped token with Cloud API `AcquireSandboxInstanceToken` or `agr api call AcquireSandboxInstanceToken --request '{"InstanceId":"<instance-id>"}' -o json`, and pass it in header `X-Access-Token` or query `access_token`. Read `https://dl.tencentags.com/agr-docs/zh/docs/1814/132313.md` and `https://dl.tencentags.com/agr-docs/zh/docs/1814/132406.md` for fixed-host routing and signed download URLs.
- **Application code and remote MCP clients (AGS API Key)**:
  - Use E2B SDK (`e2b-code-interpreter` or `e2b`, v2.0+) to create, connect to, and kill sandboxes, run code or shell commands (`sandbox.commands.run`), transfer files, and resolve port URLs (`sandbox.get_host(port)`).
  - Use hosted Code MCP to connect Cursor, Claude Desktop, or other remote MCP clients.
- **Local stdio MCP (CAM AK/SK)**:
  - Run `agr mcp serve` when an MCP client should invoke `agr` directly with CAM credentials. Add `--read-only` for read-only queries, and pass `--allow-dir <path>` only for trusted local directories.

## AGS API Key lifecycle

- **One-time plaintext visibility**. `agr apikey create --name <name> -o json` returns the plaintext `ApiKey` once. Subsequent `agr apikey list -o json` calls return only `MaskedKey`. Store the key immediately in a secrets manager or ignored `.env` file.
- **Key verification**. Confirm `API_KEY_STATUS_ACTIVE` in `agr apikey list -o json` and validate with a live E2B SDK or MCP request.
- **Quota and revocation**. API key quotas apply per `SubAccountUin` (`LimitExceeded.APIKeyQuota`). Delete unused or compromised keys with `agr apikey delete <key-id>`.

## E2B Python and JavaScript SDK

- **SDK version**. Use E2B SDK v2.0 or newer (for example `e2b-code-interpreter` or `e2b`).
- **Regional domain**. Set `E2B_DOMAIN` to the bare regional host (for example `ap-guangzhou.tencentags.com`) with no `https://` prefix or trailing path.
- **Required settings**. Set `E2B_API_KEY=<ags-api-key>` and pass an active AGS tool name as `template` (for example `code-interpreter-v1`).
- **Instance cleanup**. Call `sandbox.kill()` (or use a context manager) before exiting to avoid leaking instances against account quotas.
- **Instance mount overrides (`x-mounts`)**. Pass overrides in `metadata["x-mounts"]` as a JSON string with camelCase keys (`name`, `mountPath`, `readOnly`, `subPath`). `agr` and Cloud API `MountOptions` use PascalCase.

## Hosted Code MCP

AGS provides a managed HTTPS MCP endpoint (plain HTTP is disabled):

- **Endpoint**. Connect to `https://mcp.<region>.tencentags.com/code?toolname=<tool-name>&mode=<auto|manual>`.
- **Authentication**. Send `X-API-KEY: <ags-api-key>` in request headers. Use the `api_key` query parameter only when a client cannot set custom headers.
- **Session modes**:
  - `mode=auto` (default): Exposes 6 tools (`run_code`, `run_command`, `write_file`, `read_file`, `get_sandbox`, `set_sandbox_timeout`), creates one sandbox on first call, and cleans it up when the session ends.
  - `mode=manual`: Exposes 7 tools for explicit instance lifecycle control. It replaces `get_sandbox` with `create_sandbox` and `delete_sandbox`, and all other calls require `sandbox_id`.
- **Session recovery**. On `SESSION_NOT_FOUND`, re-initialize the MCP connection to start a new session. In `manual` mode, call `delete_sandbox` when finished.
