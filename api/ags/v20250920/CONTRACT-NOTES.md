# AGS v20250920 contract notes

The canonical `api/ags/v20250920/api.json` (MD5 `d53c42a5c5c4314bf9376ad3953dad30`)
combines the [published Volume and VolumeTemplate contract][tccli-ags] with
the `StartSandboxInstance` and WAA updates from #207.

## Volume and VolumeTemplate public contract (#190)

The snapshot supplies eight Volume and VolumeTemplate actions and 26 objects.
Stable records the actions as `raw_only`. The `agr volume` and
`agr volume-template` management commands remain preview-only.

The public create responses declare only `RequestId`. Preview preserves the
backend create response members `CreateVolumeResponse.Volume` and
`CreateVolumeTemplateResponse.VolumeTemplate` through two additive operations.
Retire each response operation and its coverage bindings when the public
snapshot declares the matching member.

- The public `CreateVolumeRequest` omits `SourceVolumeId`. The preview
  `volume create` command rejects it locally as an unknown request member.
- The canonical [`CreateVolumeTemplateRequest.VolumeNamePattern`][tccli-create-template-name]
  keeps upstream `required: false`. The preview API overlay retains the
  required field for `volume-template create` in help, schema and local
  missing-input validation. Before sending the request, the CLI checks that
  the supplied pattern contains exactly one literal `${reuse_key}`. The
  pattern is limited to 256 characters and the derived volume name is
  limited to 128 characters. [`VolumeTemplate.VolumeNamePattern`][tccli-template-name]
  documents these limits.
  When upstream `tccli` marks `CreateVolumeTemplateRequest.VolumeNamePattern`
  as `required: true`, `apipatch rebase` marks the preview replacement
  `OBSOLETE`. Remove both `test` guards and the `replace` operation from
  `api/ags/v20250920/api.patch.json` together with the
  `/objects/CreateVolumeTemplateRequest/members/VolumeNamePattern/required`
  binding in `api/ags/v20250920/e2e-coverage.yaml`, update the matching
  `required: false` notes in `api/ags/v20250920/help.patch.json` and this file,
  and rerun `go run ./cmd/internal/cobragen`.
- [`CreateVolumeTemplateRequest.DefaultCapacity`][tccli-create-template-capacity]
  describes a reserved field with no effect for COS or CFS.
  [`VolumeTemplate.DefaultCapacity`][tccli-template-capacity] documents the
  AgentCBS compatibility field as a positive integer with a Gi suffix and no
  leading zeros. Creation uses `StorageSpec.AgentCbs.Capacity`. If both
  capacity fields are supplied, their values must match. An update changes
  capacity for newly derived volumes. Reused volumes keep their capacity.
- [`Volume.StorageType`][tccli-volume-type] and
  [`VolumeTemplate.StorageType`][tccli-template-type] list `Cos`, `Cfs` and
  `AgentCbs`. Preview help and schema use these case-sensitive request values.
  [`Volume.AccessMode`][tccli-volume-access-mode] notes that AgentCbs volumes
  use `ReadWriteOnce`, and the template descriptions require
  [`--access-mode ReadWriteOnce`][tccli-template-access-mode],
  [`--reclaim-policy Retain`][tccli-template-reclaim-policy], and omission of
  [`--storage-role-arn`][tccli-template-storage-role] for AgentCbs templates.
  Signed loopback tests verify all three request shapes, including
  `--storage-type AgentCbs` with the `AgentCbs` payload member. Live probes on
  `ap-chongqing` (2026-12-11) confirmed that both `CreateVolume` and
  `CreateVolumeTemplate` accept `StorageType: "AgentCbs"` (with `ReadWriteOnce`,
  `Retain`, and `Capacity: "20Gi"`, transitioning `CREATING` -> `ACTIVE`;
  `CreateVolumeTemplate` also populates `DefaultCapacity`) and reject
  `AgentCBS` with `InvalidParameter` (`StorageType must be one of [Cos Cfs AgentCbs], got "AgentCBS"`).
  Existing live lifecycle coverage also exercises COS and CFS. The upstream
  [volume create prose][tccli-create-volume-type] lists `Cos` and `Cfs`, and the
  [template create prose][tccli-create-template-type] spells the data disk backend `AgentCBS`.
- Public response fields marked `value_allowed_null: true` can carry JSON null.
  `CreatedAt` and `UpdatedAt` use RFC 3339 strings when present and non-null.
  CLI loopback tests cover explicit null passthrough for `MountedInstanceId`,
  whose public metadata declares `value_allowed_null: false`.

[tccli-ags]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json
[tccli-create-volume-type]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L3313-L3320
[tccli-create-template-type]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L3412-L3419
[tccli-create-template-name]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L3421-L3428
[tccli-create-template-capacity]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L3430-L3437
[tccli-volume-access-mode]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L10823-L10833
[tccli-volume-type]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L10857-L10866
[tccli-template-access-mode]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L11023-L11032
[tccli-template-reclaim-policy]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L11034-L11043
[tccli-template-type]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L11067-L11076
[tccli-template-name]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L11078-L11087
[tccli-template-capacity]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L11089-L11098
[tccli-template-storage-role]: https://github.com/TencentCloud/tencentcloud-cli/blob/0ee914d167d9bc87c387e448ea15d3af30d6bde9/tccli/services/ags/v20250920/api.json#L11100-L11109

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
