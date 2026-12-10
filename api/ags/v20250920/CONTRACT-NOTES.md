# AGS v20250920 contract notes

## Image pre-cache list pagination and filters (#191)

The preview overlay follows the 2026-12-03 contract described in
[TencentCloudAgentRuntime/ags-cli#191][precache-issue] for the same AGS
`v20250920` service. The canonical `api.json` stays untouched for pagination.
Only the preview overlay adds `DescribePreCacheImageListRequest.Offset`
and `.Limit` and exposes their flags. The current Go SDK request has neither
member. `needsDynamic` selects the signed JSON transport so both fields,
including explicit `Offset: 0`, reach the service without typed SDK decoding.

In preview, a non-null `Offset` (including zero) or `Limit` selects standard
pagination. That mode is mutually exclusive with non-null `MaxResults` and
non-empty, non-null `NextToken`. Standard responses return an empty
`NextToken`. The service defaults `NeedTotalCount` to true in standard mode
and false in cursor mode. Explicit false omits `TotalCount`. The CLI forwards
supplied pagination and total-count fields, including JSON null and empty
`NextToken` values.

`Filters` is already canonical, so its help updates apply to both channels.
`image` matches up to five case-insensitive literal prefixes and sorts results
by image address and ID in ascending order. `pre-cache-image-repository-id`
matches an exact repository ID. If an older image cursor is rejected, requery
the first page without it. Signed loopback fixtures verify forwarding the
filter values and preview pagination fields. The read-only patch coverage
scenario requires at least two tasks to verify positive offsets.

When upstream tccli publishes both pagination members, sync the exact
snapshot, fold the flag mapping, help and validation into the common command,
and retire the corresponding overlay operations and coverage bindings. Retain
the pagination regressions in both channels and regenerate both schemas.

[precache-issue]: https://github.com/TencentCloudAgentRuntime/ags-cli/issues/191

## Source of the keepalive and log format members

The preview overlay adds `KeepaliveConfiguration` (`KeepaliveMode`,
`KeepaliveTimeout`), `AutoPause`, `AutoResume` to `CreateSandboxToolRequest`,
`UpdateSandboxToolRequest`, `StartSandboxInstanceRequest`,
`UpdateSandboxInstanceRequest`, `SandboxTool` and `SandboxInstance`, and
`LogConfiguration.ContentFormat` to `LogConfiguration`.

- Public candidate source: the AGS contract description published in
  `TencentCloudAgentRuntime/ags-cli#172` (2026-11-13), which names the same AGS
  service, API version `v20250920`, endpoint `ags.tencentcloudapi.com` and
  resource namespace as this repository. The downloaded `tccli` canonical
  `api.json` was byte-identical to `api/ags/v20250920/api.json` and contains
  none of the members, so this is **not** an upstream sync.
- `api/ags/v20250920/api.json` stays untouched; the members live only in
  `api.patch.json` and therefore only in the preview channel.
- Transport strategy: no SDK upgrade and no handwritten SDK structs. The
  existing `needsDynamic` compatibility check routes the seven affected actions
  (`CreateSandboxTool`, `UpdateSandboxTool`, `StartSandboxInstance`,
  `UpdateSandboxInstance`, `DescribeSandboxToolList`,
  `DescribeSandboxInstanceList`, `DescribeSandboxInstances`) through the signed
  raw request path, and `apivalue.Extend` keeps unknown response members.
- No client-side defaults: `KeepaliveConfiguration` may be absent entirely and
  the CLI never fills `{}`, a mode, a duration or `false`. `KeepaliveTimeout`
  keeps the spelling the caller sent (for example `600s`, `5m`, `30m`).
  `ContentFormat` is neither defaulted to `raw` nor case-normalized locally.

- Observed on the live service (ap-guangzhou, 2026-11-17):
  `CreateSandboxTool` rejects `LogConfiguration.CLSConfig` when
  `NetworkConfiguration.NetworkMode` is `SANDBOX` with
  `InvalidParameterValue.CLSConfig` and the message "LogConfiguration.CLSConfig
  cannot be used when NetworkMode is SANDBOX (sidecar requires network access to
  push logs to CLS)". A CLS topic therefore needs a network mode with egress; the
  CLI sends the user's choice unchanged and adds no validation of its own.
- Observed on the live service (ap-guangzhou, 2026-11-17): `CreateSandboxTool`
  rejects `LogConfiguration.CLSConfig` on the built-in tool types with
  `InvalidParameter` and the message "LogConfiguration with CLSConfig is only
  supported for custom sandbox type for now". A tool that ships logs to CLS is
  therefore `ToolType: custom` with a `CustomConfiguration`; the restriction is
  service-side ("for now"), and the CLI again sends the caller's choice
  unchanged. A CLS topic is not required for the rejection: an `auto`
  `ContentFormat` without a topic is rejected on any tool type with
  "LogConfiguration.CLSConfig.TopicId is required when ContentFormat is auto".
- Observed on the live service (ap-guangzhou, 2026-11-17): a `custom` tool must
  name its start command. Omitting `CustomConfiguration.Command` is rejected with
  `MissingParameter` and "usage: CustomConfiguration.Command is required".
- Recorded outcome, not a documented rule: a `custom` tool whose
  `CustomConfiguration` the service accepts can still stop at `Status: FAILED`
  within seconds with `StatusReason` "FailedOperation.DependencyUnavailable:
  Internal server error". The service names no more specific cause, and the
  attempts that hit it differed in image, registry type, resources, ports and
  probe as well as in command, so this document records the outcome only and
  attributes no cause to it. What is reproducible: the configuration this
  repository's live log scenario uses - a public image, an image registry type
  that the public schema lists and the account's own custom tools use, a
  `Command` that starts the sandbox agent, and the agent's `/health` endpoint
  declared both as the probe and as a port - does reach `ACTIVE`, and has the
  same shape as the custom tools already running in the account. Every
  precondition on this path is service-side; the CLI validates none of them.

## Review status

Not yet accepted by an AGS API owner. The inheritance order (instance member >
tool current value > platform default `REQUEST`/`10m`), the `300s`-`1800s`
window and the `raw`/`auto` semantics are claims from the issue, verified in
this repository by a loopback fixture and by the registered live scenarios, not
by an API owner confirmation. The live scenarios prove configuration
persistence, per-member inheritance, normalization and cleanup; they do not
exercise the server-side log extraction engine, data-plane renewal or actual
log delivery.

Evidence boundary for the invalid-value matrix: service-side rejections are
observed through `agr api call` (raw pass-through), while unknown top-level
members are rejected locally by the request contract. Local rejections are
never reported as backend evidence.

## Exit condition

The authority for these commands is the effective API contract, so the patch may
only be retired once the official base contract itself carries these members: the
`api.json` this repository builds from has `KeepaliveConfiguration`,
`AutoPause`, `AutoResume` and `LogConfiguration.ContentFormat` as contract
members, and the generated metadata snapshots reflect them. A vendored SDK that
happens to contain the fields is not sufficient: the SDK is a generated client
for the same contract and can lead or lag it, so SDK compatibility is checked
separately and never decides whether a patch entry is still needed.

When the base contract absorbs these members, remove the corresponding
`api.patch.json` additions and the bindings for the absorbed entries from
`e2e-coverage.yaml`. The coverage plan is derived from the remaining patch
differences and rejects stale bindings. Keep bindings for any behavior still in
the overlay.

Keep the two `sandbox.*` scenarios as regression tests for the absorbed
behavior. Once a scenario's last patch binding is removed, change its
`tests/apicontract` spec to require the assertion IDs from
`patchscenarios.Registry` directly. Retain its result and cleanup checks, and
update the manifest guards to check only behavior still in the overlay.
Run the absorbed cases against the stable channel as well.

Move the matching editorial help to `help.json` and remove the corresponding
`help.patch.json` overrides. Regenerate both channels with
`go run ./cmd/internal/cobragen`, run `apipatch coverage`, and verify the
affected commands, text output and README labels in both channels.
