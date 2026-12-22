# Changelog

All notable changes to this project will be documented in this file.

## [0.9.0] - 2026-12-22

Starting with `v0.9.0`, `stable` and `preview` share a single `agr` binary per
platform. The binary defaults to `stable` mode; enable preview with
`AGR_UNSTABLE_PREVIEW=1`. Entries below cover both modes relative to `v0.8.0`
(stable) and `v0.9.0-preview.1` (preview); preview-only items or extensions are
marked `[Preview]`. See the [v0.8.0 release notes](https://github.com/TencentCloudAgentRuntime/ags-cli/releases/tag/v0.8.0)
for the full `v0.8.0` changelog. Users upgrading from `v0.9.0-preview.1` also
inherit all shared changes and breaking changes from `v0.8.0` (such as required
credential `--scope`, `~/.agr/config.toml`-only config discovery, rejecting
`ndjson` as the default output, and updated error codes) and should review those
release notes.

### Breaking Changes
- Single-binary runtime preview: the `-tags=preview` build switch was removed
  (Go silently ignores unknown build tags). Even `vX.Y.Z-preview.N` prerelease
  binaries default to `stable` mode unless `AGR_UNSTABLE_PREVIEW=1` is set
  (empty/unset defaults to `stable`). Invalid `AGR_UNSTABLE_PREVIEW` values
  return `INVALID_CONFIG` (exit 2); direct recovery commands (`explain`, `init`,
  `config.*`) remain runnable on the stable tree, while `version` and `--help`
  (including on recovery commands) still fail with exit 2.
- Explicit `null` handling in unified signed JSON transport: the unified signed
  JSON transport now sends explicit `null` values for optional request fields
  instead of omitting them—for example, `ModifyDeployment.Tags` in both modes
  and `UpdateSandboxInstance.Metadata` in `stable` mode (preview already passed
  `UpdateSandboxInstance.Metadata: null` through). Explicit empty arrays (`[]`)
  still pass through; omit optional fields to preserve previous omission behavior.
- Strict integer range validation: mapped API request inputs now validate and
  reject out-of-range signed/unsigned integers (including nested object fields)
  locally with exit code 2 instead of forwarding invalid values.
- `agr doctor -o json` now reports `Status: "failed"` for non-partial failures
  previously reported as `"partial"` (for example, when the connectivity probe
  returns `InternalError`, `Failure.Code` remains `DOCTOR_CHECKS_FAILED` and
  exit code remains 1).

### Features
- **Single unified binary & runtime preview**: ship one `agr` binary per
  platform, defaulting to `stable` mode; experimental commands and fields are
  unknown without suggesting activation. Enable preview only via
  `AGR_UNSTABLE_PREVIEW=1` (no stability SLA): text mode prints one `[PREVIEW]`
  notice to stderr (except shell completion), JSON envelopes include
  `Meta.Channel: "preview"` and a warning before `--jq` without a stderr text
  notice, and control-plane requests use `User-Agent: agr-cli/<version>` with
  `(preview)` appended when preview is enabled.
- **`agr tool update --log-configuration`**: update `CLSConfig` and `LogSources`;
  **[Preview]** also supports setting `LogConfiguration.ContentFormat`
  (`raw`/`auto`) on `tool update` when `AGR_UNSTABLE_PREVIEW=1`.
- **`CustomConfiguration` liveness probe and auto-restart**: support
  `LivenessProbe`, `RestartPolicy`, and `RestartConfig` on `tool create`,
  `tool update`, `tool fork`, and `instance create` (with instance-over-tool
  inheritance precedence); `agr instance debug` strips inherited liveness/restart
  settings when creating temporary debug tools while preserving explicit user
  `--custom-configuration`.
- **`APIKeyInfo.LastUsedAt`**: preserve `LastUsedAt` in `agr apikey list -o json`
  when returned by the service.
- **[Preview] Keepalive timeout minimum**: lower the minimum
  `KeepaliveConfiguration.KeepaliveTimeout` from `300s` to `120s`.
- **[Preview] Concurrent pagination for Harness & Model Provider lists**: add
  concurrent `--all` pagination with rate-limit retries, deduplication, and
  interactive stderr progress to `agr harness list`, `agr harness tool list`, and
  `agr model-provider list`.
- **Faster CLI startup & unified control-plane transport**: load commands lazily
  from static API metadata tables (~2× faster fresh-process startup for
  `--version` and `instance list --help`, zero median GCs in Linux amd64
  benchmarks) and unify all control-plane calls in both modes onto the signed JSON
  transport (removing `tencentcloud/ags` and `ags-go-sdk/sandbox/{core,code}`
  dependencies).

### Bug Fixes
- **JSON compatibility (stable and preview)**: relative to the previous releases,
  15 formerly SDK-typed actions in `stable` (from `v0.8.0`) and 16 in `preview`
  (from `v0.9.0-preview.1`, where `CreatePreCacheImageTask` and
  `DescribePreCacheImageTask` also moved from SDK-typed handling, while
  `UpdateSandboxInstance` changed only in `stable`) now use the unified signed
  JSON transport: `-o json` sorts response object keys alphabetically and
  preserves server-supplied `null`, empty arrays, extension fields, and exact
  integers beyond `int64` while keeping command projections and envelope structure
  unchanged; `agr instance pause` preserves `Instance paused: <id>` on
  `InstanceStatus=PAUSED`; transport errors follow the shared sender without the
  SDK's regional circuit breaker.
- **Large-integer precision in `--jq`**: preserve large integer precision when
  filtering JSON output with `--jq` across commands.
- **Temporary-instance cleanup on cancellation**: keep temporary-instance cleanup
  running after context cancellation and preserve redacted cleanup diagnostics
  alongside the primary failure.
- **Read-only token cache inspection in `agr doctor`**: inspect the token cache
  without creating its directory and report cached-token counts.
- **Mobile tunnel JSON cleanliness and registry recovery**: keep auxiliary `adb`
  output off JSON stdout in `agr instance mobile disconnect -o json` and recover
  cleanly when the local tunnel registry file contains `null`.
- **Error explanations and global schema scope**: drive `agr explain` from a shared
  error-code table with cached lookups and document global runtime/startup failure
  codes in top-level `agr schema -o json` `FailuresScope`.
- **[Preview] Harness & Model Provider schema, failure declarations, and hints**:
  correct `SupportsDryRun` in `agr schema` for `harness` (`create`, `delete`,
  `update`) and `model-provider` (`create`, `update`), add command-specific failure
  declarations across Harness and Model Provider commands (including create,
  update, revisions, ACP, prompt, web, and list), and update `agr harness tool get`
  secret-setup hints to include `--scope <scope>`.

### Docs
- Document single-binary runtime preview usage (`AGR_UNSTABLE_PREVIEW=1`),
  available preview command groups and flags/fields, invalid-value recovery
  exceptions, and runtime notices in `README.md`, `README-zh.md`, `HARNESS.md`,
  `HARNESS-zh.md`, and contribution guides; update installation and download
  examples to `v0.9.0`.
- Document `agr tool update --log-configuration` (including preview
  `ContentFormat`) in command help, schema, and README guides; document
  `CustomConfiguration` liveness probe and auto-restart fields and
  instance-over-tool inheritance in command help and schema; and sync upstream
  `PreCacheImage` response metadata (`IdleTTL`, `ExpireTime`,
  `PreCacheImageRepositoryId`) into the API contract.

## [0.8.0] - 2026-12-15

### Breaking Changes
- Missing required positional arguments now generally return
  `MISSING_REQUIRED_ARG` instead of `INVALID_USAGE` (exit 2), including
  `completion`, `explain`, and incomplete `config set` calls. A standalone
  `config set --token` rejects whitespace-only values.
- JSON help rejects invalid flags. Unknown topics on `agr help <topic> -o json`
  and invalid `--jq` expressions in JSON help report `Command: "help"` and exit
  2. Repeated output flags use the final value. Disabled help flags and
  arguments after `--` no longer trigger help.
- `instance login` reports Connect PTY errors as `DATA_PLANE_SESSION_ERROR`;
  read the uppercase Connect code from the `ConnectCode:` line on stderr.
- Remote exceptions in `instance code run` include `REMOTE_CODE_FAILED` in
  JSON and NDJSON output (exit 255). Nonzero `instance exec` and
  `instance mobile adb` results include `REMOTE_COMMAND_FAILED` in JSON
  output, and exit 1 now reports status `failed` instead of `partial`; stdout,
  stderr, and process exit codes are preserved.
- `credential secret set` and `get` now require a nonblank `--scope`;
  `delete` omits `--scope` to delete all scopes for a user and rejects
  explicit blank values. `credential oauth2 complete` requires nonblank
  `--user-id` and `--session-uri`.
- `--provider-config` and secret `--metadata` require arrays of objects with
  exact string fields (`Key`/`Value` and `Name`/`Value`, respectively);
  missing or unknown keys and `null` values return `INVALID_JSON_FLAG`
  locally.
- Default configuration discovery reads only `~/.agr/config.toml`. Replace
  undocumented dotted environment aliases (such as `AGR_AUTH.*`) with
  `TENCENTCLOUD_SECRET_ID`, `TENCENTCLOUD_SECRET_KEY`, `TENCENTCLOUD_TOKEN`,
  or `AGR_SANDBOX_DEFAULT_USER`. Boolean config values coerce to
  `true`/`false` instead of `1`/`0`.
- Configuring `ndjson` as the default output in the config file or
  `AGR_OUTPUT` now fails ordinary commands with `INVALID_CONFIG` (exit 2).
  `agr status` displays the configuration error and `agr doctor` exits 2. Set
  the default to `text` or `json` and pass `-o ndjson` explicitly for
  streaming commands.
- Offset-based `--all` queries stop at 1,000 pages with `INVALID_PAGINATION`
  (exit 2); narrow filters or paginate manually. Cloud errors matching
  `RequestLimitExceeded.*` now have kind `rate_limit` and are marked
  retryable (exit 1).

### Features
- Manage account-level idle cleanup policies with
  `agr pre-cache-image-cleanup-policy create|list|update|delete`, setting
  `--idle-ttl` in minutes, hours, or days and optional registry host and
  repository pattern scopes.
- Set `--idle-ttl` on `pre-cache-image-task create` for ordinary `image`
  pre-caches: omit to inherit the account policy for new caches or preserve
  the existing TTL on reuse, pass a duration, `0` to disable idle cleanup, or
  `inherit` to restore inheritance. `pre-cache-image-task get` displays
  returned `IdleTTL` and `ExpireTime`.
- Support `--storage-mounts` (and `StorageMounts` in `--request`) on
  `instance create` and `tool update`. Tool launches accept Volume, CFS, COS,
  and Image mounts; snapshot restores accept direct COS and Image mounts;
  clones inherit source mounts. Update existing Tool Image mounts by name
  while preserving mount path and read-only settings.
- Support `--computer-configuration` (inline JSON, `@file`, or `-` for stdin)
  or set `ComputerConfiguration` in `--request` on `instance create` for WAA
  desktop `Resolution` and one-time `InitScript` overrides (including
  `InitScript.Content: ""` to skip the script for that start). Tool create,
  update, and fork accept the same WAA fields.
- Pass custom OAuth2 parameters to `credential oauth2 acquire` with
  `--custom-parameters` as a JSON array of string `Key`/`Value` objects
  inline, from `@file`, or via `-` for stdin.
- Display delayed progress on interactive text stderr during `--wait` and
  paginated `--all` queries. Resource waits use exponential polling backoff
  and retry throttled status reads within the existing timeout.
- Fetch pages concurrently in `instance list --all`, preserving offset order,
  retrying throttled pages, and reporting progress and failed offsets or
  batches in `Failure.Details` when a subsequent page or ID batch fails.
- Add `FailuresScope` and Connect/pagination detail fields to `agr schema`,
  and mark variable exit codes with `ExitCodeVaries` along with affected
  commands in `agr explain`.

### Bug Fixes
- Handle short pages and deduplicate items across pages in
  `instance list --all`; batch ID queries in groups of up to 100, query
  standalone `UNHEALTHY` once, fall back to fetched item counts when totals
  are unavailable, and include the last page's `RequestId` when returned.
- Show the submitted Tool ID in the `tool update --request` text success
  message and reject whitespace-only requests with no update fields.
- Return the same JSON schema from `agr help <command>` and
  `agr <command> --help`, including text-only commands. Point unsupported
  explicit `-o ndjson` errors (`NDJSON_REQUIRES_STREAM`) to
  `agr schema -o json`.
- Correct `agr schema` positional arguments for `instance delete`,
  `instance pause`, and `instance snapshot delete`; mark local
  `instance mobile` commands (`adb`, `disconnect`, `list`) as
  credential-free; report dry-run support for `instance delete` and
  `tool delete`; remove unreachable failure declarations such as
  `AUTH_FAILED` and `INVALID_TOOL`; and correct `agr explain` entries for
  `TOOL_NOT_FOUND`, `PARTIAL_DELETE_FAILED`, command separators, and waits.
- Resolve conflicting configuration keys deterministically, preferring
  canonical lowercase keys and nested tables.
- Identify the originating flag when reading `--provider-config`, `--metadata`,
  or `--custom-parameters` from a file or stdin fails on `credential` commands.

### Docs
- Document live `UNHEALTHY` status, `RUNNING` filters and pagination,
  combined Tool filters including `SubAccountUin`, and `--tool-ids`
  precedence. Update stable installation and download examples to v0.8.0.
- Expand command help for mount digest checks, WAA settings, cleanup
  policies, OAuth2 polling, and available language and temporary-instance
  cleanup choices.

## [0.9.0-preview.1] - 2026-11-20

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Add managed Harnesses with `agr harness`. Discover engines, configure a draft
  with multiple models and a default model, and attach Skills, Plugins and a
  Session Space. Inspect status and revision diffs, wait for publication or
  deletion, and roll back by republishing a revision. Running instances keep
  their startup configuration.
- Add `agr model-provider` to register TokenHub or OpenAI-compatible models and
  manage provider configuration and revisions. A Harness revision pins the
  model provider revisions it uses.
- Browse Marketplace Skills, Plugins and MCP servers with
  `agr harness tool list` and `agr harness tool get`. Attach pinned Registry
  versions or direct Streamable HTTP MCP endpoints, with headers and managed
  credentials where required.
- Check ACP readiness with `agr harness endpoint --check`. Send prompts,
  continue sessions and stream NDJSON with `agr harness prompt`. Connect editors
  over stdio with `agr harness acp` or use local HTTP ACP with `agr harness proxy`.
- Open the published DSH Harness console with `agr harness web`. The CLI waits
  for readiness before launching a browser. Use `--no-open` to print the URL
  without a readiness request.

### Bug Fixes
- Clarify NDJSON output errors in both channels. When explicit `-o ndjson` is
  unavailable, the CLI points to `agr schema -o json` to find supported
  streaming commands.

### Docs
- Add English and Chinese guides for managed Harness setup, session continuation,
  MCP, DSH Web, revision publication and rollback, and resource cleanup.
- Add Apache-2.0 attribution for the ACP SDK.

## [0.8.0-preview.3] - 2026-11-19

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Configure sandbox keepalive, automatic pause, and automatic resume with
  `--keepalive-configuration`, `--auto-pause`, and `--auto-resume` on Tool and
  instance create/update and Tool fork. Instances can override individual
  keepalive settings. Tool and instance get/list text output shows the returned
  settings.
- Set `LogConfiguration.ContentFormat` to `raw` or `auto` with
  `tool create/fork --log-configuration`. `auto` is available on `custom` Tools
  with outbound network access and a valid CLS topic. Tool get/list text output
  shows the returned format.
- Add `agr event list` for operational events, with `Raw` and `Aggregate`
  modes, resource filters, time windows, sorting, pagination, and text and
  JSON output.
- Add `agr gpu group list|rename|delete`, `agr gpu resource list`, and
  `agr gpu spec list` to manage resource groups and inspect purchased GPUs
  and available specifications. Use `CustomConfiguration.Resources.GPUResourceGroupId`
  to bind a GPU group. For supported WAA and GPU sandboxes,
  `agr instance create --start-mode WAIT_UNTIL_HEALTHY --wait` waits for `RUNNING`.
- Add `agr pre-cache-image-task list` to filter and paginate ordinary image
  tasks. Use `--pre-cache-type image_volume` to create and look up image-volume
  pre-cache tasks, using the image digest, address, and registry type for lookup.
  Quota responses expose `PreCacheImageConcurrency` when the service returns it.
- Upload Registry Plugin files through presigned URLs returned by
  `registry record create/update`. Reuse READY Skill or Plugin files within a
  record, and attach version metadata and Harness compatibility. Browse versions
  across records in a private Registry or `MARKETPLACE` with Harness and metadata filters.

### Bug Fixes
- Preserve `ReadyTime` in `agr pre-cache-image-task get -o json` when the service returns it.
- Reject extra positional arguments on generated commands even when `--request`
  supplies input.

### Docs
- Add examples for sandbox keepalive, CLS log format, operational events,
  Registry Plugin uploads, and image-volume pre-caching. Update stable
  installation and download examples to v0.7.2.

## [0.7.2] - 2026-11-19

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Add `agr event list` for operational events, with `Raw` and `Aggregate`
  modes, resource filters, time windows, sorting, pagination, and text and
  JSON output.
- Add `agr gpu group list|rename|delete`, `agr gpu resource list`, and
  `agr gpu spec list` to manage resource groups and inspect purchased GPUs
  and available specifications. Use `CustomConfiguration.Resources.GPUResourceGroupId`
  to bind a GPU group. For supported WAA and GPU sandboxes,
  `agr instance create --start-mode WAIT_UNTIL_HEALTHY --wait` waits for `RUNNING`.
- Add `agr pre-cache-image-task list` to filter and paginate ordinary image
  tasks. Use `--pre-cache-type image_volume` to create and look up image-volume
  pre-cache tasks, using the image digest, address, and registry type for lookup.
  Quota responses expose `PreCacheImageConcurrency` when the service returns it.
- Add Registry Plugin uploads, file reuse within a record, version metadata,
  and Harness compatibility. Browse versions across records in a private
  Registry or `MARKETPLACE` with Harness and metadata filters.

### Bug Fixes
- Preserve `ReadyTime` in `agr pre-cache-image-task get` when the service returns it.
- Reject extra positional arguments on generated commands even when `--request`
  supplies input.

### Docs
- Add operational event, Registry Plugin upload, and image-volume pre-cache
  examples. Update installation and download examples to v0.7.2.

## [0.8.0-preview.2] - 2026-11-03

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Add `agr instance lookup <instance-id> [instance-id...]` to query 1–100 known
  instances in the current region. Accept positional IDs or `--request` with
  inline JSON, `@file`, or stdin, and provide text and JSON output. Results use
  persisted lifecycle states without live container health queries; missing or
  inaccessible instances may be omitted, and an empty result succeeds.
- Support `CustomConfiguration.SecurityContext` for Tool creation, update and
  fork, and instance creation and debug. Configure `Privileged` and
  `Capabilities.Add/Drop`, preserve explicit `Privileged:false`, and retain
  source security settings when forking without an override.

### Bug Fixes
- This release has no Bug Fixes.

### Docs
- Add instance lookup examples, permission requirements and result semantics
  to the README and command help; update installation examples to stable v0.7.1.
- Expand security configuration, volume reference and Tool fork examples.
  Clarify whole-object/whole-array replacement and the API's default
  `Privileged:true` behavior when security restrictions are omitted.
- Update API descriptions for instance timeout changes and Tool list filtering
  by access policy, and align volume reference descriptions with the public API.

## [0.7.1] - 2026-10-30

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Add `agr instance lookup <instance-id> [instance-id...]` to query 1–100 known
  instances in the current region. Accept positional IDs or `--request` with
  inline JSON, `@file`, or stdin, and provide text and JSON output. Results use
  persisted lifecycle states without live container health queries; missing or
  inaccessible instances may be omitted, and an empty result succeeds.
- Support `CustomConfiguration.SecurityContext` for Tool creation, update and
  fork, and instance creation and debug. Configure `Privileged` and
  `Capabilities.Add/Drop`, preserve explicit `Privileged:false`, and retain
  source security settings when forking without an override.
- Support existing Volume and VolumeTemplate references in `StorageMounts`
  for stable Tool creation and fork, using a volume ID/name or a template name
  and optional `ReuseKey`. Volume and VolumeTemplate management commands remain
  preview-only.

### Bug Fixes
- This release has no Bug Fixes.

### Docs
- Add instance lookup examples, permission requirements and result semantics
  to the README and command help; update installation examples to v0.7.1.
- Expand security configuration, volume reference and Tool fork examples.
  Clarify whole-object/whole-array replacement and the API's default
  `Privileged:true` behavior when security restrictions are omitted.
- Update API descriptions for instance timeout changes and Tool list filtering
  by access policy.

## [0.8.0-preview.1] - 2026-10-16

### Breaking Changes
- Move Session Space commands from `agr session-space ...` to
  `agr session space ...`, and schema IDs from `session-space.*` to
  `session.space.*`. The old paths and IDs have no aliases; update preview
  scripts to use the new paths.
- `agr volume-template create` now requires `--volume-name-pattern` (or
  `VolumeNamePattern` in `--request`), matching the server contract. Include
  `${reuse_key}` in the volume name and storage path patterns.
- Some failures of existing commands now return a different `Failure.Code`,
  `Failure.Kind`, or exit code. Update scripts that branch on these fields:
  - `ClientError.NetworkError` now has `Kind=network` instead of `error`, with a
    connectivity-oriented hint and an `agr explain` entry; the exit code stays 1.
  - `agr instance mobile connect` startup failures that returned
    `INTERNAL_ERROR` (exit 1) now keep the background tunnel's classification,
    such as `PORT_IN_USE` (exit 2), `TUNNEL_AUTH_FAILED` (exit 4),
    `TUNNEL_READY_TIMEOUT`, `TUNNEL_EXITED`, or the cloud API error code.
  - `agr instance login --non-interactive` run from a terminal now returns
    `TTY_REQUIRED` instead of `CLI_ERROR`; the exit code stays 2. Without a
    TTY, the command already returned `TTY_REQUIRED` and is unchanged.
  - `agr pre-cache-image-task get` without a complete selector returns
    `MISSING_REQUIRED_INPUT` instead of `INVALID_USAGE` or
    `MISSING_REQUIRED_FLAG`; the exit code stays 2.
- An unknown command with `--help -o json` now fails with `INVALID_USAGE` and
  exit code 2, consistent with text mode, instead of printing root help with
  exit code 0. Use `agr --help -o json` or `agr schema -o json` to list
  commands.

### Features
- Add human-readable text output for Session Space, Session, and Event
  commands, including details, tables, and pagination. `agr session get` now
  exposes `--num-recent-events` and `--after-timestamp`; its current API
  response has no event list, so use `agr session event list` to read history.
- Add Beta sandbox snapshot commands (`agr instance snapshot create`, `list`,
  and `delete`). `agr instance create` can now clone an existing instance with
  `--source-instance-id` or restore an ACTIVE disk-only snapshot into a new
  instance with `--snapshot-id`.
- Add `--pre-cache-image-id` to `agr pre-cache-image-task get`, as an
  alternative to the image digest, image, and registry type selector. Pre-cache
  task JSON output preserves `PreCacheImageId` from creation and the ID,
  source type, cached size, creation time, and last-used time from retrieval
  when returned by the service.
- `--debug` and `AGR_DEBUG=1` now also save full redacted debug logs to
  `~/.agr/logs/` and print the log path on exit; `--debug-log <path>` enables
  debug and appends to a chosen file. Failures keep their original cause, with
  known credential values redacted.
- Failures now include optional `Failure.Details` context, such as the stage,
  operation, path, endpoint, HTTP status, and request ID, for configuration,
  file, cloud API, proxy, and mobile tunnel errors. `agr schema -o json` now
  lists the global flags in `GlobalFlags`.

### Bug Fixes
- Pass the effective cloud STS token and explicit `--cloud-endpoint` to the
  background tunnel process in `agr instance mobile connect`, fixing lost
  `--token` credentials and ignored endpoint overrides.
- Fix token collisions in `agr credential secret get` and
  `agr credential oauth2 acquire`: use `--workload-identity-token` for the
  business WorkloadIdentityToken. The global `--token` flag now consistently
  supplies the cloud STS token, alongside `TENCENTCLOUD_TOKEN` and `auth.token`.
- Report a failure when `agr instance file download` cannot finish writing to
  stdout or to the local file, instead of reporting success.
- Report configuration file parse errors with the file path, line, and column.
- Report `RequiresAuth: true` and the authentication failure codes for
  `deployment get`, `deployment list`, `volume list`, and
  `volume-template list`, and Session/Space/Event read commands in
  `agr schema` and `agr explain`.
- Use the JSON Schema type `integer` instead of `int64` for Registry list
  pagination fields in `agr schema`.
- Limit `deployment proxy` and `instance proxy` failure diagnostics to the
  upstream origin unless `--verbose` is set, so request paths that carry
  credentials are not logged by default.

### Docs
- Add snapshot, restore, and clone workflows, the Session workflow, Registry
  commands, and debug log troubleshooting to README and README-zh, and update
  the installation examples to v0.7.0.
- Correct `agr instance delete` help to describe its TTY confirmation and
  `--yes` behavior.
- Base API patch verification requirements in CONTRIBUTING and
  PATCH-VERIFICATION on the impact of each change.

## [0.7.0] - 2026-10-16

### Breaking Changes
- Some failures of existing commands now return a different `Failure.Code`,
  `Failure.Kind`, or exit code. Update scripts that branch on these fields:
  - `ClientError.NetworkError` now has `Kind=network` instead of `error`, with a
    connectivity-oriented hint and an `agr explain` entry; the exit code stays 1.
  - `agr instance mobile connect` startup failures that returned
    `INTERNAL_ERROR` (exit 1) now keep the background tunnel's classification,
    such as `PORT_IN_USE` (exit 2), `TUNNEL_AUTH_FAILED` (exit 4),
    `TUNNEL_READY_TIMEOUT`, `TUNNEL_EXITED`, or the cloud API error code.
  - `agr instance login` without interactive mode returns `TTY_REQUIRED`
    instead of `CLI_ERROR`; the exit code stays 2.
  - `agr pre-cache-image-task get` without a complete selector returns
    `MISSING_REQUIRED_INPUT` instead of `INVALID_USAGE` or
    `MISSING_REQUIRED_FLAG`; the exit code stays 2.
- An unknown command with `--help -o json` now fails with `INVALID_USAGE` and
  exit code 2, consistent with text mode, instead of printing root help with
  exit code 0. Use `agr --help -o json` or `agr schema -o json` to list
  commands.

### Features
- Add Registry lifecycle commands for registries, records, versions, approval
  decisions, remote preview/sync, audit logs, and Skill package transfer URLs.
- Add Session commands for session spaces (`agr session space`), sessions, and
  event append/list, with filtering, pagination, structured event payloads,
  and human-readable text output.
- Add Beta sandbox snapshot commands (`agr instance snapshot create`, `list`,
  and `delete`). `agr instance create` can now clone an existing instance with
  `--source-instance-id` or restore an ACTIVE disk-only snapshot into a new
  instance with `--snapshot-id`.
- Add `--pre-cache-image-id` to `agr pre-cache-image-task get`, as an
  alternative to the image digest, image, and registry type selector.
- `--debug` and `AGR_DEBUG=1` now also save full redacted debug logs to
  `~/.agr/logs/` and print the log path on exit; `--debug-log <path>` enables
  debug and appends to a chosen file. Failures keep their original cause, with
  known credential values redacted.
- Failures now include optional `Failure.Details` context, such as the stage,
  operation, path, endpoint, HTTP status, and request ID, for configuration,
  file, cloud API, proxy, and mobile tunnel errors. `agr schema -o json` now
  lists the global flags in `GlobalFlags`.

### Bug Fixes
- Fix token collisions in `agr credential secret get` and
  `agr credential oauth2 acquire`: use `--workload-identity-token` for the
  business WorkloadIdentityToken. The global `--token` flag now consistently
  supplies the cloud STS token, alongside `TENCENTCLOUD_TOKEN` and `auth.token`.
- Report a failure when `agr instance file download` cannot finish writing to
  stdout or to the local file, instead of reporting success.
- Report configuration file parse errors with the file path, line, and column.
- Report `RequiresAuth: true` and the authentication failure codes for
  `deployment get` and `deployment list` in `agr schema` and `agr explain`.
- Limit `deployment proxy` and `instance proxy` failure diagnostics to the
  upstream origin unless `--verbose` is set, so request paths that carry
  credentials are not logged by default.

### Docs
- Add snapshot, restore, and clone workflows, the Session workflow, Registry
  commands, and debug log troubleshooting to README and README-zh, and update
  the installation examples to v0.7.0.
- Correct `agr instance delete` help to describe its TTY confirmation and
  `--yes` behavior.
- Base API patch verification requirements in CONTRIBUTING and
  PATCH-VERIFICATION on the impact of each change.

## [0.7.0-preview.1] - 2026-09-18

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Add Session Space and Session lifecycle commands, including event append/list,
  filtering, pagination, and structured event payloads.
- Add Registry lifecycle commands for registries, records, versions, approval
  decisions, remote preview/sync, audit logs, and Skill package transfer URLs.
- Add Volume and VolumeTemplate lifecycle commands with COS and CFS storage
  support, plus direct and template-derived mounts for sandbox tools that are
  preserved when a tool is forked.

### Bug Fixes
- This release has no Bug Fixes.

### Docs
- This release has no documentation changes.

## [0.6.7] - 2026-09-18

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Add `--computer-configuration` to Tool create, update, and fork workflows,
  with WAA and OSWorld configuration support preserved through get, list, and
  fork results.
- Add token pagination to `agr instance list` through `--max-results`,
  `--next-token`, and `--need-total-count`, with the returned cursor normalized
  as `Pagination.NextCursor`.
- Add isolated stable and preview release channels from the same source branch.
  `agr version -o json` now reports the binary channel, while stable releases
  continue to own `latest` and Homebrew distribution.

### Bug Fixes
- Correct machine-readable command schemas to use JSON Schema-style `array`
  and `integer` property types and keep API-backed request fields synchronized
  with their CLI flags.
- Correct Instance metadata help and examples to use the service-supported
  `Name` and `Value` fields.

### Docs
- Document the API patch verification process and the stable/preview
  contribution and release workflow.

## [0.6.6] - 2026-08-27

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Add generated `agr deployment create`, `get`, `list`, `update`, and `delete`
  commands backed by the official AGS API metadata, with human-readable text
  output, complete JSON responses for scripts, list filters, and opt-in waiting
  for deletion.
- Add `agr deployment proxy` for local HTTP, SSE, and WebSocket debugging, with
  local-to-remote port mapping, lazy token refresh, and in-memory affinity
  session discovery, reuse, and rotation.

### Bug Fixes
- This release has no Bug Fixes.

### Docs
- Add practical Deployment creation, update, filtering, deletion, and local
  proxy guidance to README and README-zh.

## [0.6.5] - 2026-08-21

### Breaking Changes
- This release has no Breaking Changes.

### Features
- This release has no new Features.

### Bug Fixes
- Correct machine-readable command schemas so update operations are marked as
  mutations, workflow commands require authentication, custom image registries
  are accepted by pre-cache commands, and JSON schemas expose the same examples
  as command help.
- Make `agr instance debug` follow the shared instance-create lifecycle policy,
  return structured wait failures instead of polling known terminal states until
  timeout, and provide a retry hint after temporary-resource cleanup.
- Align `agr instance list --filters` status help with current persisted states
  and document the special filtering and pagination behavior of the derived
  `UNHEALTHY` status.

### Docs
- This release has no documentation changes.

## [0.6.4] - 2026-08-06

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Add 17 workflow commands for managing workload identities, access tokens,
  credential providers, managed secrets, and OAuth2 authorization through the
  new `agr identity` and `agr credential` command groups.
- Add operation-aware `--wait` to Instance and Tool lifecycle commands,
  including deletion. Waiting now follows backend-aligned final outcomes,
  reports failed or preempted operations, and includes timeout diagnostics for
  unfamiliar statuses.
- Add `agr update` and a non-blocking background update check with a 24-hour
  cache. Interactive text commands show update notices without delaying normal
  command execution or contaminating JSON output.
- Show progress spinners while creating instances and tools in interactive text
  terminals, while keeping JSON, redirected, and non-interactive output clean.
- Add unified error classification with inline fix commands and
  `agr explain <CODE>` guidance for actionable failures.
- Refresh AGS API metadata and expose `instance pause --memory` and
  `instance resume --timeout`, together with expanded storage, tool type, and
  custom image registry help.

### Bug Fixes
- Install to `$HOME/.local/bin` when `/usr/local/bin` is not writable, honoring
  `INSTALL_DIR` and avoiding implicit `sudo` in non-root environments.
- Report the actual status returned by `instance pause` instead of always
  claiming that the instance is paused.

### Docs
- Document non-root installer fallback behavior and the corresponding `PATH`
  setup in README and README-zh.

## [0.6.3] - 2026-07-15

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Add deletion safeguards to `agr instance delete` and `agr tool delete`:
  interactive terminals now show the target resources and request confirmation,
  `--dry-run` previews deletions, and `--yes`/`-y` skips confirmation. Existing
  non-interactive workflows continue without prompts.
- Add official Homebrew Tap support through
  `brew install TencentCloudAgentRuntime/tap/agr-cli`, with stable releases
  automatically triggering Formula validation and updates.
- Strengthen CI with GitHub Actions workflow linting, an aggregate `CI Gate`,
  and unit tests on both Linux and macOS.

### Bug Fixes
- Build fully static Linux release binaries to prevent `GLIBC_2.34 not found`
  failures on older distributions such as Tencent Linux and CentOS 7/8.
- Remove duplicate direct COS uploads from the release workflow and leave COS
  synchronization to the GitHub release webhook, preventing a successful
  GitHub Release from being reported as failed by a later duplicate upload.
- Wait for live lifecycle instances to reach `PAUSED` before resuming them,
  removing a pause/resume race from the lifecycle smoke tests.

### Docs
- Document the official Homebrew Tap installation command in README and
  README-zh.
- Document `CI Gate` and `gitleaks` as the required status checks in both
  contribution guides.

## [0.6.2] - 2026-06-12

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Add ADB tunnel health detection with automatic recovery for mobile
  instances. Unreachable tunnels now enter a degraded state, `mobile list`
  reports the real tunnel status, and `mobile list --prune` can clean up
  unreachable tunnel entries.
- Add the official AGR CLI download source at `https://dl.tencentags.com/agr-cli`,
  with the one-line installer using this source by default and GitHub Releases
  available as a fallback via `AGR_DOWNLOAD_MIRROR=github`.
- Publish release artifacts to the official download source from the release
  workflow, including versioned artifacts and the `latest/install.sh` and
  `latest/VERSION` pointers.

### Bug Fixes
- Fix ADB tunnel hangs after network disruption, sandbox sleep/wake, or remote
  adbd restart by closing stale local TCP connections and forcing ADB to
  reconnect with a fresh protocol handshake.
- Sync `api/ags/v20250920/api.json` from the upstream tccli API definition.

### Docs
- Update README and README-zh installation instructions to use the official
  download source by default.

## [0.6.1] - 2026-06-05

### Breaking Changes
- This release has no Breaking Changes.

### Features
- This release has no new features.

### Bug Fixes
- Fix `agr instance debug` JSON flags (`--mount-options`, `--metadata`, `--custom-configuration`) now correctly support `@file` and `-` (stdin) as documented.
- Fix `agr instance debug` text output showing wrong `ToolID` (showed input flag value instead of the created debug tool ID).
- Fix `agr instance debug --tool-name` lookup using wrong API field; now uses `Filters` correctly.
- Fix `agr instance debug` invalid JSON input showing `internal error`; now shows `INVALID_JSON_FLAG` with a clear hint.
- Fix `agr instance login` with a non-existent instance ID showing `internal error` instead of `INSTANCE_NOT_FOUND`.
- Fix README manual install commands referencing wrong filename version (`agr-0.5.0-*` instead of `agr-0.6.1-*`).

### Docs
- Update `agr instance debug` examples in README to use `--tool-id`/`--tool-name` flags and remove non-existent `--debug-tool-name` flag.

## [0.6.0] - 2026-06-02

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Tencent Cloud STS session tokens are now supported via `--token`,
  `TENCENTCLOUD_TOKEN`, and `[auth].token` for temporary AK/SK
  credentials. (Upstream-Issue: 15)
- `agr instance debug --tool-id <id>` creates a debug tool from an existing
  sandbox tool by switching the startup command to `/envd` and adding
  the envd image mount. (Upstream-Issue: 3)
- `agr tool fork <source-tool-id> --tool-name <new-tool-name>` creates a
  new tool by copying create-capable settings from an existing tool, with
  create-like flags available for explicit overrides. (Upstream-Issue: 5)
- `agr instance list --all` fetches all instance-list pages for the
  current configured region and includes the region in aggregated
  output. (Upstream-Issue: 4)
- Normal command help now includes Format, Values, and Examples for
  complex flags such as `--filters`, `--tool-ids`, `--instance-ids`,
  `--network-configuration`, `--tags`, and `--storage-mounts`.
  (Upstream-Issue: 7)
- Command help now renders grouped `Example - ...:` sections across
  public leaf commands, and `agr schema` exposes command examples plus
  complex flag format/examples/values metadata. (Upstream-Issue: 46)
- Per-flag detailed help is available via `--<flag> --help`, exposed in
  both text and `-o json` output and in `agr schema` JSON.

### Bug Fixes
- Service-side TencentCloud errors now include `RequestId` alongside
  `Code` and `Message` in CLI error output, and text-mode error output
  renders `Error`, `Code`, and `RequestId` on dedicated, uniformly
  labeled lines (instead of the previous `Error: <message> (<code>)`
  format), so all three service-side identifiers needed for a
  TencentCloud support handoff are easy to read and copy-paste.
- `agr instance login` now reports PTY/envd data-plane session failures
  explicitly instead of collapsing them into a generic internal error,
  and no longer treats a remote shell exit as a CLI failure: when the
  user types `exit` the command now propagates the remote shell's exit
  code as the CLI process exit status without rendering an error
  envelope, mirroring `ssh` behavior. (Upstream-Issue: 13)
- `agr version` now extracts commit hash and build timestamp from Go
  module pseudo-versions when VCS build info is unavailable (e.g.
  binaries installed via `go install @latest`), and prints
  `n/a (go install)` instead of the bare literal `unknown` for `commit`
  and `built` when the binary was produced by
  `go install <module>@<tag>` (Go does not stamp VCS metadata for
  module-cache builds). Pseudo-version installs and ldflags-stamped
  release binaries are unchanged. (Upstream-Issue: 6)
- Live test binary builds now disable Go VCS stamping so race-test gate
  runs do not fail in worktrees where Git metadata cannot be inspected.
- CI gofmt and changelog-gate failures resolved by formatting
  `internal/cli/flaghelp.go` and changing the `## [Unreleased]` heading
  to `## Unreleased` so it does not trip the version-heading regex.
- `agr instance file upload` and `agr instance file download` now emit a
  command-specific hint when an unknown flag (such as `--source` or
  `--target`) is passed, pointing at the positional `<instance-id>
  <local-path|-> <remote-path>` form instead of the generic
  `agr --help` pointer. (Upstream-Issue: 20)

### Docs
- `make go-install` target installs the binary to `$GOPATH/bin` with
  full version metadata injected via ldflags; README and README-zh
  installation docs updated to recommend pre-built binaries.

## [0.5.1] - 2026-05-29

### Breaking Changes
- This release has no Breaking Changes.

### Features
- Add a one-line installer script (`install.sh`) and include it in release
  artifacts.

### Bug Fixes
- This release has no Bug Fixes.

### Docs
- Add per-platform installation instructions for Linux, macOS, and Windows.

## [0.5.0] - 2026-05-22

### Breaking Changes
- 0.5.0 is not backward-compatible with 0.4.0. Command layout, flag
  sets, request input handling, and machine-readable output all change
  significantly in this release.
- Existing shell scripts, wrappers, CI jobs, and any automation that
  calls `agr` should be reviewed before upgrading.
- If you consume JSON or NDJSON output, revalidate parsers against the
  new `agr.v1` / `agr.events.v1` contracts.

### Features
- The CLI is reorganized around a clearer resource-oriented command
  tree, with more consistent help text and machine-readable command
  metadata.
- New support commands are available for day-to-day use:
  `agr schema`, `agr doctor`, `agr explain`, and
  `agr config {show,set,path}`.
- `agr instance code run` and `agr instance exec` now support temporary
  sandbox workflows with `--create-temp-instance`, cleanup policy
  control, and `Data.ExecutionContext` in JSON output.
- `agr api call <Action> --request ...` provides a raw control-plane
  escape hatch for advanced debugging and unsupported operations.
- Control-plane endpoint selection (`--cloud-endpoint`) and data-plane
  domain selection (`--domain`) are now clearly separated.
- JSON output and streaming behavior are more consistent across the CLI,
  including richer failure metadata and execution context reporting.

### Bug Fixes
- This release has no Bug Fixes.

### Docs
- Refresh the README and changelog to document the `agr` command
  surface, the `0.5.0` migration, and the updated quick-start guidance.
- Use `agr --help` and `agr schema <command> -o json` as the primary
  references when updating existing automation to the new surface.

## [0.4.0] - 2026-04-28

### Added
- Surface a backend-agnostic `Secure` flag on the `Instance` type (Cloud: `Secure = AuthMode != "NONE"`; E2B: `Secure = envdAccessToken != ""`); `ags instance login` now skips access-token acquisition and omits the `X-Access-Token` header / webshell `access_token` query parameter when the instance is not secure, and `ags instance create` no longer fails to cache a token for such instances
- Add `--auth-mode` flag to `ags instance create` / `ags instance start` accepting `DEFAULT`, `TOKEN`, `NONE`, `PUBLIC`; cloud backend passes it through as `AuthMode`, while E2B backend translates it into the `secure` + `network.allowPublicTraffic` request fields

### Changed
- Upgrade Tencent Cloud SDK (`tencentcloud-sdk-go/tencentcloud/ags` and `common`) to v1.3.87 to pick up the new `AuthMode` field on sandbox instances

### Fixed
- Fix `mobile connect` showing generic "tunnel process exited without ready message" instead of the actual error; daemon subprocess now sends error details via stdout so the parent process can display them to the user

## [0.3.1] - 2026-03-18

### Fixed
- Redirect tunnel subprocess stderr to `~/.ags/tunnel-<id>.log` instead of parent terminal, preventing background reconnection logs from polluting the user's shell
- Add max consecutive dial failure limit to stop infinite reconnection when sandbox is deleted or token expired
- Disconnect old ADB address before cleanup when reconnecting the same sandbox, preventing stale offline devices
- Wait for ADB protocol handshake to complete after `adb connect`, avoiding "error: closed" on the first user command
- Remove TCP port probe from `mobile list` to prevent preemption of active ADB sessions; use PID-based zombie detection instead

## [0.3.0] - 2026-03-17

### Added
- Add `mobile` command group (`ags mobile`) with `connect`, `disconnect`, `list`, `adb`, and `tunnel` subcommands for secure ADB access to remote Android sandboxes through encrypted WebSocket tunnels
- Add `--mode` flag to `instance login` command with `pty` (default) and `webshell` modes; PTY mode connects a native terminal session directly in the current console without requiring a browser or ttyd binary
- Add mobile ADB command documentation in both English and Chinese

### Fixed
- Fix `instance create --tool-id` not being passed to Cloud backend API; ToolID is now preferred over ToolName when specified

## [0.2.1] - 2026-03-13

### Changed
- Expand supported tool types from `code-interpreter` and `browser` to also include `mobile`, `osworld`, `custom`, and `swebench`

## [0.2.0] - 2026-03-09

### Added
- Add `--user` flag to `exec`, `file`, and `instance login` commands to specify the user identity for data plane operations (default: "user")
- Add `sandbox.default_user` configuration option in config.toml for setting the default user globally
- Add unified top-level `region`, `domain`, and `internal` configuration fields to replace backend-specific duplicates
- Add `--region`, `--domain`, and `--internal` global CLI flags
- Add `AGS_REGION`, `AGS_DOMAIN`, and `AGS_INTERNAL` environment variables
- Add dedicated configuration reference documentation (`docs/ags-config.md`)

### Changed
- Unify region/domain/internal configuration: all data plane and control plane operations now read from top-level config fields instead of backend-specific `[e2b]` or `[cloud]` sections
- Control plane clients (`CloudControlPlane`, `E2BControlPlane`) now use unified config for region and domain
- Normalize `internal` flag into `domain` at config resolution time: when `internal=true`, the domain is automatically prefixed with `internal.` (e.g., `internal.tencentags.com`), ensuring consistent endpoint construction for both E2B and Cloud backends

### Deprecated
- Config fields `e2b.region`, `e2b.domain`, `cloud.region`, `cloud.internal` are deprecated in favor of top-level `region`, `domain`, `internal`
- CLI flags `--e2b-region`, `--e2b-domain`, `--cloud-region`, `--cloud-internal` are deprecated in favor of `--region`, `--domain`, `--internal`
- Environment variables `AGS_E2B_REGION`, `AGS_E2B_DOMAIN`, `AGS_CLOUD_REGION`, `AGS_CLOUD_INTERNAL` are deprecated in favor of `AGS_REGION`, `AGS_DOMAIN`, `AGS_INTERNAL`

## [0.1.2] - 2026-02-11

### Changed
- E2B backend now supports token acquisition via GET /sandboxes/{id}, removing the limitation that tokens were only available at instance creation time
- Unified token recovery logic for both Cloud and E2B backends when token cache is missing

## [0.1.1] - 2026-01-20

### Changed
- Separate control plane and data plane with token caching

## [0.1.0] - 2026-01-16

### Added
- Initial release
- Update module path to github.com/TencentCloudAgentRuntime/ags-cli
- Replace all git.woa.com references with github.com/TencentCloudAgentRuntime/ags-go-sdk v0.0.10
