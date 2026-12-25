# 更新日志

本项目的所有重要更改都将记录在此文件中。

## [0.10.0] - 2026-12-25

相对 `v0.9.0` 的单一二进制发布。`agr` 二进制默认以 `stable` 模式运行；通过
`AGR_UNSTABLE_PREVIEW=1` 启用预览。仅预览可用或预览扩展项标注 `[Preview]`。

### 破坏性变更
- **云 API 错误分类、可重试性与退出码**：引入 197 条公开 AGS 云错误码目录后，共
  71 条目录云错误更新了 `Kind`、`Retryable` 或退出码（其中 16 条改变了退出码）。
  具体而言，`LimitExceeded.*` 与裸 `ResourceInsufficient` 现报告
  `Kind: "conflict"` 且 `Retryable: false`（原为 `Kind: "rate_limit"` 且
  `Retryable: true`；退出码仍为 1），而裸 `LimitExceeded` 与
  `ResourceInsufficient.*`（如 `ResourceInsufficient.SubnetIP` 与
  `ResourceInsufficient.AllocatableQuota`）从 `Kind: "error"` 调整为
  `Kind: "conflict"`（`Retryable: false`，退出码 1）；匹配
  `RequestLimitExceeded.*` 的限流错误保持 `Kind: "rate_limit"` 与
  `Retryable: true`。此外，`IpInBlacklist` 与 `IpNotInWhitelist` 现报告
  `Kind: "auth"`（退出码由 1 改为 4），`UnknownParameter`、`UnsupportedRegion` 等
  14 条参数/支持性错误报告 `Kind: "usage"`（退出码由 1 改为 2），`InternalError`、
  `ServiceUnavailable` 等 18 条瞬态服务端错误与 `ResourceUnavailable` 等 9 条资源
  暂不可用错误（`Kind: "conflict"`）现标记为 `Retryable: true`，
  `FailedOperation.Timeout` 报告 `Kind: "timeout"`（`Retryable: false`，退出码
  1）。请检查依赖 `Failure.Kind`、`Failure.Retryable` 或退出码的脚本分支与重试
  策略。
- **沙箱文件鉴权失败**：`agr instance file upload` 与
  `agr instance file download` 遇到沙箱文件接口 HTTP 401 响应时，现分类为
  `FILE_AUTH_FAILED`（`Kind: "auth"`，退出码 4，`Failure.Details` 包含
  `HTTPStatus: 401`），不再返回通用错误（`INTERNAL_ERROR`，退出码 1）。
- **`agr explain` 云错误码大小写输出与离线分类**：旧版 `agr explain` 在文本输出
  与 JSON `Data.Code` 中将所有错误码强制转为全大写（如 `AUTHFAILURE.REGISTRY`）。
  新版对内嵌云错误码目录精确匹配返回标准 PascalCase 拼写（如
  `AuthFailure.Registry`），家族回退与未知错误码保留调用方输入拼写（CLI 内部错误
  码保持全大写）。此外，相对 `v0.9.0`，离线 `agr explain -o json` 在 197 条目录
  云错误码中共有 74 条的 `Data.Kind`、`Data.Retryable` 或 `Data.ExitCode` 发生
  变化（例如 `RequestLimitExceeded.IPLimitExceeded` 从 `error` / `false` 变为与
  运行时一致的 `rate_limit` / `true`）。按全大写精确匹配或依赖离线 `agr explain`
  分类与重试判断的脚本请同步复核调整。
- **隐式 `envd` `user` → `root` 回退**：当省略 `--user` 且 `sandbox.default_user`
  未设置或为 `"user"` 时，如果沙箱镜像缺少 `user` 账号，`agr instance exec`、
  `login`、`file upload` 与 `file download` 现会自动回退至 `root` 而不再失败。
  如需将执行身份固定为 `user` 并在账号缺失时失败，请显式传入 `--user user`。
  `agr init` 生成的新配置文件已将 `[sandbox]` 下的默认值改为注释
  `# default_user = "user"`。

### 新功能
- **内置 stdio MCP 服务器（`agr mcp serve`）**：新增 `agr mcp` 命令组与面向 AI
  宿主的 `agr mcp serve` stdio MCP 服务器，在服务运行期间将 `stdout` 严格隔离为
  MCP JSON-RPC 帧。默认暴露 10 个核心沙箱/Tool 操作及覆盖当前通道全部可选命令的
  只读 `agr_search` 发现工具；可重复传入的 `--include <command-id>` 会替换整个
  默认工具集合（并移除 `agr_search`）以按需启用经审计的长尾命令（`stable` 66 个
  可选 / 27 个只读；**[Preview]** 85 个可选 / 38 个只读，自动反映预览命令字段），
  `--read-only` 仅允许只读工具并在与非只读 `--include` 冲突时于启动阶段失败。
  支持基于 `os.Root` 与大小限制的 `--allow-dir` 安全文件访问
  （`LOCAL_FILE_ACCESS_DISABLED`、`OUTPUT_TOO_LARGE`）、破坏性删除工具强制
  `confirm: true`（除非支持并传入 `dry_run: true`）、实时
  `notifications/progress` 进度通知、MCP 变更工具（`instance.{create,pause,resume,update}`、
  `tool.{create,fork,update}`、`deployment.delete` 及 **[Preview]**
  `harness.delete`）在 `wait: true` 超时或失败时保留已确认资源的 `Data` 与
  `Meta.Effects` 并将 `WAIT_TIMEOUT` 标记为 `Retryable: false`，同时为只读命令
  补全 `read:` `Output.Effects`。
- **镜像预热分页、镜像卷查询与私有仓库配置**：
  - 为 `agr pre-cache-image-task list` 新增标准分页（`--offset`、`--limit`）与
    `--pre-cache-type`（`image` 或 `image_volume`），并对命令行 flag 与
    `--request` 实施本地 `INVALID_PAGINATION` 校验（退出码 2）：要求
    `Offset >= 0`、`Limit` 在 `1..100`、拒绝标准分页字段为 `null`，并拒绝将
    `Offset`/`Limit` 与 `MaxResults` 或非空 `NextToken` 混用；保持空字符串
    `NextToken`（`""`）与标准分页共存、纯游标请求（含纯游标 `null` 字段）透传，
    以及 `image_volume` 的 `Offset > 20000` 上限由服务端校验。同时同步更新服务端
    契约说明：`--filters` 的 `image` 过滤规则已更新为不区分大小写的字面左前缀
    匹配（最多 5 个值，原说明为子串匹配，沿用镜像名中间片段可能查不到结果），且
    旧游标失效时需从第一页重新查询。
  - 支持通过 `pcvol-` ID 在 `agr pre-cache-image-task get` 中查询 `image_volume`
    任务（`--pre-cache-type image_volume --pre-cache-image-id ...`），继续拒绝混用
    ID 与镜像三元组字段（`CONFLICTING_INPUTS`）。
  - 为 `agr pre-cache-image-task create` 新增 `--image-registry-config`（支持内联
    JSON、`@file` 或 `-` 标准输入），用于配置私有仓库凭据 `CredentialId` 及 VPC
    网络 `NetworkConfig`（`VpcId`、`SubnetId`、`SecurityGroupId`）。
- **内嵌 AGS 云错误码目录与 `agr explain` 增强**：内嵌 197 条公开 AGS 云错误码
  目录，供云端错误分类与离线 `agr explain` 共享，为 `AuthFailure.Registry`、
  `AuthFailure.CLSPushLog`、`ResourceNotFound.StorageMount` 与
  `ResourceInsufficient.SubnetIP` 等提供针对性修复建议，并将云端业务失败提示路由至
  `agr explain <code>`（本地凭据与网络诊断仍指向 `agr doctor`）。
- **安全的 `envd` 数据面用户与 Shell 回退**：在 `agr instance exec`、`login`、
  `file upload` 与 `file download` 中自动执行隐式 `user` → `root` 回退，在已产生
  远端输出或活跃流连接时绝不重放。对于 `file upload`，可回卷输入（本地文件路径及
  普通文件重定向如 `< large.bin`）不受 4 MiB 限制、仍可回卷并以 `root` 重传；
  仅管道、FIFO 等不可回卷输入会缓冲已读取的前缀，已读取超过 4 MiB 时不再重试。
  如需将执行账号固定为 `user`，请显式指定 `--user user`。同时在缺少 bash 的精简
  镜像中，`agr instance exec` 与 `login` 自动从 `/bin/bash` 回退至 `/bin/sh`。
- **增强 `agr instance debug` 诊断与按摘要锁定的 `envd`**：将挂载的 `envd` 镜像固定
  为按摘要锁定的 `envd:0.5.14-oci` 镜像；在文本与 JSON 输出中新增可选的
  `SourceCommand`、`SourceArgs` 与 `SourceProbe`（源 Tool 配置时输出）、
  `Connection.Exec`（文本输出键名为 `Exec`）与有序 `CleanupCommands`；调试 Tool
  构建进入 `FAILED` 时返回携带 `StatusReason` 的 `WAIT_FAILED`（原为通用
  `INTERNAL_ERROR`，退出码仍为 1）。
- **资源等待失败原因**：在 `WAIT_FAILED` 与 `WAIT_PREEMPTED` 错误消息及 JSON
  `Failure.Details` 中新增非空的实例 `StopReason` 与 Tool `StatusReason` 输出，
  同时保留既有 Deployment 与 **[Preview]** Harness 的 `StatusReason` 报告。
- **原生 `tencent-ags` Agent Skill**：新增 `skills/tencent-ags/`（包含 `SKILL.md`、
  `references/INDEX.md` 及 `access-and-sdk.md`、`custom-image.md`、
  `network-storage-iam.md`、`triage.md` 运维护栏），并附带对照实时 `agr` 命令树的
  CI 自动校验。

### Bug 修复
- **生成 API 命令的默认文本输出**：修复纯生成的 `SourceAPICli` 命令在默认/`-o text`
  模式下 stdout 为空的问题，现输出格式化 JSON——覆盖 `stable` 21 个命令（全部 19 个
  `registry.*` 命令及 `gpu group delete`、`gpu group rename`）与 **[Preview]** 额外
  8 个命令（`volume.*` 与 `volume-template.*`），同时保留 `session.*` 的自定义文本
  渲染。
- **诊断脱敏、`--jq` 凭据安全与帮助引导**：在诊断输出与 JSON `Warnings` 中对经由
  flag 或 stdin 传入的受管密钥脱敏，同时不改写标准顶层 `Failure.Details` 字段名；注册
  运行时凭据后隐藏 `--jq` 求值错误详情为 `[REDACTED]`，并为语法/编译错误统一加上
  `invalid --jq expression` 前缀；缺少必填 flag 时指向对应子命令的 `--help`。
- **下载流清理与预览 Prompt 快照**：`agr instance file download` 在早错返回时及时
  关闭响应体并取消传输上下文；**[Preview]** `harness prompt` 在输出终态 NDJSON
  事件前冻结已流式接收的回复与工具调用快照，并保留终端 `Failure`。

### 文档
- 更新 `README.md` 与 `README-zh.md`：扩充中英文 `MCP Server` / `MCP 服务器` 宿主
  配置与 Agent 工作流指南，新增 `Agent Skill`（`tencent-ags`）安装与使用说明，并
  更新命令一览条目、`pre-cache-image-task` 分页、`image_volume`、私有仓库配置与
  raw-only `DeletePreCacheImage` `PreCacheType` 用法，将
  `agr instance debug` 的 `envd` 镜像引用更新为按摘要锁定的 `envd:0.5.14-oci`，并
  将安装、手动下载与校验示例更新至 `v0.10.0`。
- 更新命令 `--help` 与 `agr schema`：涵盖 `agr mcp` / `agr mcp serve`、
  `pre-cache-image-task` 分页、`image_volume` ID 查询与 `IdleTTL`、
  `--image-registry-config` 以及 `agr instance debug`。
- 更新 `agr explain` 条目：`CONFIRMATION_REQUIRED`、`CONFLICTING_INPUTS`、
  `FILE_AUTH_FAILED`、`INVALID_LOCAL_PATH`、`INVALID_PAGINATION`、
  `LOCAL_FILE_ACCESS_DISABLED`、`MISSING_REQUIRED_INPUT`、`OUTPUT_TOO_LARGE`、
  `WAIT_FAILED` 与 `WAIT_PREEMPTED`。

## [0.9.0] - 2026-12-22

自 `v0.9.0` 起，`stable` 与 `preview` 共用每个平台的一个 `agr` 二进制，默认以
`stable` 模式运行；通过 `AGR_UNSTABLE_PREVIEW=1` 启用预览。下列条目同时覆盖相对
`v0.8.0`（stable）与 `v0.9.0-preview.1`（preview）的变更；仅预览可用或预览扩展项
标注 `[Preview]`。完整 `v0.8.0` 变更见
[v0.8.0 发布说明](https://github.com/TencentCloudAgentRuntime/ags-cli/releases/tag/v0.8.0)。
从 `v0.9.0-preview.1` 升级的用户还会继承 `v0.8.0` 的全部共用变更与破坏性变更（如
必需的凭据 `--scope`、`~/.agr/config.toml` 独占配置发现、拒绝将 `ndjson` 设为默认输出、
以及更新的错误码等），应查阅该发布说明。

### 破坏性变更
- 单一二进制运行时预览：已移除 `-tags=preview` 构建开关（Go 会静默忽略未知构建标签）。
  即使是 `vX.Y.Z-preview.N` 预发布版二进制也默认 `stable` 模式，除非设置
  `AGR_UNSTABLE_PREVIEW=1`（未设置或为空默认为 `stable`）。无效的
  `AGR_UNSTABLE_PREVIEW` 值返回 `INVALID_CONFIG`（退出码 2）；可直接调用的恢复类命令
  （`explain`、`init`、`config.*`）仍在 stable 命令树上可用，而 `version` 与 `--help`
  （含恢复类命令上的 `--help`）仍以退出码 2 失败。
- 统一签名 JSON 传输中的显式 `null`：对可选请求字段现发送显式 `null` 而非省略——例如
  两种模式下的 `ModifyDeployment.Tags`，以及 `stable` 模式下的
  `UpdateSandboxInstance.Metadata`（preview 此前已透传
  `UpdateSandboxInstance.Metadata: null`）。显式空数组（`[]`）仍透传；省略可选字段可
  保持先前的省略行为。
- 严格整数范围校验：已映射的 API 请求输入现会在本地校验并拒绝越界的有符号/无符号整数
  （含嵌套对象字段），以退出码 2 失败，不再转发无效值。
- `agr doctor -o json` 遇到原先报告为 `"partial"` 的非部分成功错误时，现报告
  `Status: "failed"`（例如连通性探测返回 `InternalError` 时，`Failure.Code` 仍为
  `DOCTOR_CHECKS_FAILED`，退出码仍为 1）。

### 新功能
- **单一统一二进制与运行时预览**：每个平台发布一个 `agr` 二进制，默认 `stable` 模式；
  实验性命令与字段视为未知且不提示启用。仅通过 `AGR_UNSTABLE_PREVIEW=1` 启用预览（无
  稳定性 SLA）：文本模式向 stderr 输出一次 `[PREVIEW]` 提示（Shell 补全除外），JSON
  输出包含 `Meta.Channel: "preview"` 及 `--jq` 过滤前的警告且不额外向 stderr 打印文本
  提示，控制面请求使用 `User-Agent: agr-cli/<version>`，启用预览时追加 `(preview)`。
- **`agr tool update --log-configuration`**：更新 `CLSConfig` 与 `LogSources`；
  **[Preview]** 在 `AGR_UNSTABLE_PREVIEW=1` 时还可以在 `tool update` 上设置
  `LogConfiguration.ContentFormat`（`raw`/`auto`）。
- **`CustomConfiguration` 存活探针与自动重启**：在 `tool create`、`tool update`、
  `tool fork` 和 `instance create` 上支持 `LivenessProbe`、`RestartPolicy` 与
  `RestartConfig`（实例优先于 Tool 继承）；`agr instance debug` 创建临时调试 Tool 时
  会剥离继承的存活/重启设置，同时保留用户显式传入的 `--custom-configuration`。
- **`APIKeyInfo.LastUsedAt`**：当服务端返回时，`agr apikey list -o json` 保留
  `LastUsedAt`。
- **[Preview] 保活超时下限**：`KeepaliveConfiguration.KeepaliveTimeout` 最小值从 `300s`
  降至 `120s`。
- **[Preview] Harness 与模型提供方列表并发分页**：为 `agr harness list`、
  `agr harness tool list` 和 `agr model-provider list` 新增并发 `--all` 分页，含限流
  重试、去重与交互式 stderr 进度。
- **更快的 CLI 启动与统一控制面传输**：从静态 API 元数据表惰性加载命令（Linux amd64
  基准下 `--version` 与 `instance list --help` 新进程启动约快 2 倍，GC 次数中位数为 0），
  两种模式的控制面调用统一为签名 JSON 传输（移除对 `tencentcloud/ags` 与
  `ags-go-sdk/sandbox/{core,code}` 的依赖）。

### Bug 修复
- **JSON 兼容性（stable 与 preview）**：相对先前版本，`stable`（自 `v0.8.0`）中原先
  SDK 类型的 15 个 Action 与 `preview`（自 `v0.9.0-preview.1`）中 16 个 Action（其中
  `CreatePreCacheImageTask` 与 `DescribePreCacheImageTask` 也从 SDK 类型处理迁移，
  `UpdateSandboxInstance` 仅在 `stable` 变更）现均使用统一签名 JSON 传输：`-o json`
  按字母顺序输出响应对象键，保留服务端 `null`、空数组、扩展字段及超出 `int64` 的整数，
  命令投影与 envelope 结构不变；`agr instance pause` 在 `InstanceStatus=PAUSED` 时仍
  输出 `Instance paused: <id>`；传输错误由统一发送层处理，不再使用 SDK 地域熔断。
- **`--jq` 大整数精度**：在各命令用 `--jq` 过滤 JSON 输出时保留大整数精度。
- **取消时的临时实例清理**：上下文取消后继续执行临时实例清理，并在主失败旁保留脱敏的
  清理诊断信息。
- **`agr doctor` 只读令牌缓存检查**：在不创建目录的前提下检查令牌缓存并报告已缓存令牌
  数量。
- **移动端隧道 JSON 纯净度与注册表恢复**：`agr instance mobile disconnect -o json`
  时避免辅助 `adb` 输出进入 JSON stdout；本地隧道注册表文件含 `null` 时可干净恢复。
- **错误说明与全局 schema 范围**：`agr explain` 基于共享错误码表并缓存查询；顶层
  `agr schema -o json` 的 `FailuresScope` 记录全局运行时/启动失败码。
- **[Preview] Harness 与模型提供方 schema、失败声明与提示**：修正 `agr schema` 中
  `harness`（`create`、`delete`、`update`）与 `model-provider`（`create`、`update`）的
  `SupportsDryRun`；为 Harness 与 Model Provider 各命令（含 create、update、修订、ACP、
  prompt、web 与 list）补充命令级失败声明；更新 `agr harness tool get` 密钥配置提示以
  包含 `--scope <scope>`。

### 文档
- 在 `README.md`、`README-zh.md`、`HARNESS.md`、`HARNESS-zh.md` 及贡献指南中说明
  单一二进制运行时预览（`AGR_UNSTABLE_PREVIEW=1`）、可用预览命令组与 flag/字段、
  无效值恢复例外及运行时提示；安装与下载示例更新至 `v0.9.0`。
- 在命令帮助、schema 与 README 指南中补充 `agr tool update --log-configuration`
  （含预览 `ContentFormat`）；在命令帮助与 schema 中说明 `CustomConfiguration` 存活探针
  与自动重启字段及实例优先于 Tool 的继承；将上游 `PreCacheImage` 响应元数据
  （`IdleTTL`、`ExpireTime`、`PreCacheImageRepositoryId`）同步到 API 契约。

## [0.8.0] - 2026-12-15

### 破坏性变更
- 缺少必填位置参数时，通常会返回 `MISSING_REQUIRED_ARG`（原为 `INVALID_USAGE`，
  退出码仍为 2），涵盖 `completion`、`explain` 及缺参的 `config set`。单独使用
  `config set --token` 时，值不能仅含空白字符。
- JSON 帮助会拒绝无效选项。`agr help <topic> -o json` 遇到未知主题时，或 JSON
  帮助遇到无效的 `--jq` 表达式时，返回 `Command: "help"` 并以 2 退出。
  重复指定输出格式时以最后一次为准。禁用的帮助选项与 `--` 后的参数不再触发帮助。
- `instance login` 的 Connect PTY 错误统一返回 `DATA_PLANE_SESSION_ERROR`，可从
  stderr 的 `ConnectCode:` 行读取大写的 Connect 错误码。
- `instance code run` 的远程异常在 JSON 和 NDJSON 中包含 `REMOTE_CODE_FAILED`
  （退出码仍为 255）。`instance exec` 和 `instance mobile adb` 非零退出时，JSON
  包含 `REMOTE_COMMAND_FAILED`，退出码为 1 时状态由 `partial` 改为 `failed`，同时
  保留原始输出和进程退出码。
- `credential secret set` 和 `get` 必须提供非空白的 `--scope`；`delete` 省略时
  删除该用户的所有作用域，显式传入空白值会报错。`credential oauth2 complete` 必须
  提供非空白的 `--user-id` 和 `--session-uri`。
- `--provider-config` 和密钥的 `--metadata` 必须传入对象数组，每个对象仅允许包含
  两个字符串字段（分别为 `Key`/`Value` 与 `Name`/`Value`）；缺少键、未知键或
  `null` 值会在本地返回 `INVALID_JSON_FLAG`。
- 默认配置探测仅读取 `~/.agr/config.toml`。请将未文档化的点号环境变量别名（如
  `AGR_AUTH.*`）替换为 `TENCENTCLOUD_SECRET_ID`、`TENCENTCLOUD_SECRET_KEY`、
  `TENCENTCLOUD_TOKEN` 或 `AGR_SANDBOX_DEFAULT_USER`。配置文件中的布尔值转为
  `true`/`false`（原为 `1`/`0`）。
- 在配置文件或 `AGR_OUTPUT` 中将默认输出设为 `ndjson` 时，普通命令会返回
  `INVALID_CONFIG`（退出码 2），`agr status` 会显示配置错误，`agr doctor` 以 2
  退出。请将默认值设为 `text` 或 `json`，流式命令显式传入 `-o ndjson`。
- 基于偏移量分页的 `--all` 查询上限为 1,000 页，超限返回 `INVALID_PAGINATION`
  （退出码 2），请缩小筛选范围或手动分页。匹配 `RequestLimitExceeded.*` 的云端
  错误类型改为 `rate_limit` 并标记为可重试（退出码仍为 1）。

### 新功能
- 新增 `agr pre-cache-image-cleanup-policy create|list|update|delete` 管理账号级
  镜像预热空闲清理策略，支持按分钟、小时或天设置 `--idle-ttl`，并按镜像仓库主机
  和仓库路径规则限定范围。
- 普通镜像预热支持 `pre-cache-image-task create --idle-ttl`：省略时新建缓存继承
  账号策略、复用缓存保留原 TTL；支持传入自定义时长、`0`（禁用清理）或 `inherit`
  （恢复继承）。`pre-cache-image-task get` 展示服务返回的 `IdleTTL` 和
  `ExpireTime`。
- `instance create` 和 `tool update` 支持 `--storage-mounts`（及 `--request` 中
  的 `StorageMounts`）。从 Tool 启动支持 Volume、CFS、COS 和 Image 挂载，从快照
  恢复支持直接挂载 COS 和 Image，克隆时继承源实例挂载；支持按名称更新 Tool 已有
  的 Image 挂载，并保持挂载路径和只读设置不变。
- `instance create` 新增 `--computer-configuration`（支持内联 JSON、`@file` 或
  `-` 标准输入），也可在已有的 `--request` 中指定 `ComputerConfiguration`。
  启动实例时可覆盖 WAA 桌面 `Resolution` 和一次性 `InitScript`（传入
  `InitScript.Content: ""` 可跳过本次初始化脚本）。Tool 创建、更新和 fork
  同步支持上述 WAA 字段。
- `credential oauth2 acquire` 支持通过 `--custom-parameters` 传入由字符串
  `Key`/`Value` 对象组成的 JSON 数组（支持内联 JSON、`@file` 或 `-` 标准输入）。
- 交互式文本模式下，耗时的 `--wait` 和 `--all` 分页查询会在 stderr 显示进度；
  资源等待改为指数退避轮询，并在原超时范围内重试被限流的状态查询。
- `instance list --all` 支持并发分页，按偏移量顺序合并结果，自动重试被限流的分页
  请求。后续页或 ID 批次请求失败时，`Failure.Details` 会附上已完成的进度和失败的
  偏移量或批次。
- `agr schema` 新增 `FailuresScope` 及 Connect、分页错误详情字段；`agr explain`
  以 `ExitCodeVaries` 标记退出码可变的错误并列出相关命令。

### Bug 修复
- 修复 `instance list --all` 对未满页和跨页重复项的处理：按每批最多 100 个 ID
  分批查询，单独筛选 `UNHEALTHY` 时仅查询一次，缺少总数时使用实际条目数，并保留
  服务返回的末页 `RequestId`。
- `tool update --request` 更新成功后在文本输出中显示实际提交的 Tool ID，
  并拒绝仅含空白且无更新字段的请求。
- 统一 `agr help <command>` 与 `agr <command> --help` 的 JSON schema 输出（含仅
  支持文本输出的命令）；显式传入 `-o ndjson` 但当前命令不支持时
  （`NDJSON_REQUIRES_STREAM`），提示通过 `agr schema -o json` 查找支持流式输出的
  命令。
- 修正 `instance delete`、`instance pause` 和 `instance snapshot delete` 的位置
  参数声明，将本地 `instance mobile` 命令（`adb`、`disconnect`、`list`）标记为
  无需凭据，补充 `instance delete` 与 `tool delete` 的 dry-run 声明，移除
  `AUTH_FAILED`、`INVALID_TOOL` 等不可达错误码，并修正 `agr explain` 对
  `TOOL_NOT_FOUND`、`PARTIAL_DELETE_FAILED`、命令分隔符和等待错误的说明。
- 确定性解决配置文件中的键冲突，优先采用全小写键和嵌套表。
- `credential` 命令从文件或标准输入读取 `--provider-config`、`--metadata` 或
  `--custom-parameters` 失败时，错误信息会指出对应的选项名。

### 文档
- 补充实时健康状态 `UNHEALTHY`、`RUNNING` 筛选与分页语义、包含 `SubAccountUin`
  的 Tool 组合筛选及 `--tool-ids` 优先级说明；稳定版安装和下载示例更新至 v0.8.0。
- 补充挂载镜像摘要核验、WAA 配置、清理策略、OAuth2 轮询及编程语言和临时实例清理
  选项的命令帮助。

## [0.9.0-preview.1] - 2026-11-20

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 新增托管 Harness 命令 `agr harness`。支持查看可用引擎、在草稿中配置多个模型并
  选择默认模型，以及关联 Skill、Plugin 和 Session Space。可查看状态和修订差异、
  等待发布或删除完成，并通过重新发布历史修订实现回滚。运行中的实例保留启动时的
  配置。
- 新增 `agr model-provider`，支持注册 TokenHub 或 OpenAI 兼容模型，并管理模型
  提供方的配置与修订。Harness 修订会固定所用的模型提供方修订。
- 通过 `agr harness tool list` 和 `agr harness tool get` 浏览 Marketplace
  的 Skill、Plugin 和 MCP 服务。支持关联固定的 Registry 版本，或直接接入
  Streamable HTTP MCP 地址，并按需配置请求头和托管凭据。
- 通过 `agr harness endpoint --check` 检查 ACP 是否就绪。使用
  `agr harness prompt` 发送提示、续接会话和流式输出 NDJSON。
  编辑器可通过 `agr harness acp` 使用 stdio，也可通过 `agr harness proxy`
  使用本地 HTTP ACP。
- 通过 `agr harness web` 打开已发布的 DSH Harness 控制台。CLI 会等待页面就绪后
  启动浏览器。使用 `--no-open` 可直接输出 URL，跳过就绪请求。

### Bug 修复
- 改进正式版和预览版的 NDJSON 输出错误提示。显式指定 `-o ndjson` 但当前命令
  不支持时，CLI 会提示通过 `agr schema -o json` 查找支持流式输出的命令。

### 文档
- 新增中英文托管 Harness 指南，涵盖环境准备、会话续接、MCP、DSH Web、修订发布与
  回滚及资源清理。
- 补充 ACP SDK 的 Apache-2.0 归属声明。

## [0.8.0-preview.3] - 2026-11-19

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- Tool 和实例的创建、更新及 Tool fork 支持通过 `--keepalive-configuration`、
  `--auto-pause` 和 `--auto-resume` 配置沙箱保活、自动暂停和自动恢复。实例可逐字段
  覆盖保活配置，Tool 和实例的 `get/list` 文本输出展示服务端返回的设置。
- `tool create/fork --log-configuration` 支持将 `LogConfiguration.ContentFormat`
  设置为 `raw` 或 `auto`。有出网能力且配置了有效 CLS 主题的 `custom` Tool 可使用
  `auto`。Tool 的 `get/list` 文本输出展示服务端返回的格式。
- 新增 `agr event list` 查询运维事件，支持 `Raw` 和 `Aggregate` 模式、资源筛选、
  时间窗口、排序、分页及文本和 JSON 输出。
- 新增 `agr gpu group list|rename|delete`、`agr gpu resource list` 和
  `agr gpu spec list`，可管理资源组并查看已购 GPU 和可售规格。可通过
  `CustomConfiguration.Resources.GPUResourceGroupId` 绑定 GPU 资源组。对支持的
  WAA 和 GPU 沙箱，`agr instance create --start-mode WAIT_UNTIL_HEALTHY --wait`
  会等待实例进入 `RUNNING`。
- 新增 `agr pre-cache-image-task list`，支持筛选普通镜像预热任务并分页查看。
  使用 `--pre-cache-type image_volume` 创建和查询镜像卷预热任务，查询时指定镜像
  摘要、地址和仓库类型。服务端返回 `PreCacheImageConcurrency` 时，配额响应会保留
  此字段。
- 使用 `registry record create/update` 返回的预签名 URL 上传 Registry Plugin 文件。
  支持复用同一记录中处于 `READY` 状态的 Skill 或 Plugin 文件，以及设置版本元数据和
  Harness 兼容性。可在私有 Registry 或 `MARKETPLACE` 中跨记录浏览版本，并按 Harness
  和元数据筛选。

### Bug 修复
- `agr pre-cache-image-task get -o json` 保留服务端返回的 `ReadyTime`。
- 生成的命令在通过 `--request` 提供输入时，也会拒绝多余的位置参数。

### 文档
- 补充沙箱保活、CLS 日志格式、运维事件、Registry Plugin 上传和镜像卷预热示例。
  稳定版安装和下载示例更新至 v0.7.2。

## [0.7.2] - 2026-11-19

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 新增 `agr event list` 查询运维事件，支持 `Raw` 和 `Aggregate` 模式、资源筛选、
  时间窗口、排序、分页及文本和 JSON 输出。
- 新增 `agr gpu group list|rename|delete`、`agr gpu resource list` 和
  `agr gpu spec list`，可管理资源组并查看已购 GPU 和可售规格。可通过
  `CustomConfiguration.Resources.GPUResourceGroupId` 绑定 GPU 资源组。对支持的
  WAA 和 GPU 沙箱，`agr instance create --start-mode WAIT_UNTIL_HEALTHY --wait`
  会等待实例进入 `RUNNING`。
- 新增 `agr pre-cache-image-task list`，支持筛选普通镜像预热任务并分页查看。
  使用 `--pre-cache-type image_volume` 创建和查询镜像卷预热任务，查询时指定镜像
  摘要、地址和仓库类型。服务端返回 `PreCacheImageConcurrency` 时，配额响应会保留
  此字段。
- Registry 支持上传 Plugin、复用同一记录中的文件、配置版本元数据和 Harness
  兼容性。可在私有 Registry 或 `MARKETPLACE` 中跨记录浏览版本，并按 Harness 和
  元数据筛选。

### Bug 修复
- `agr pre-cache-image-task get` 保留服务端返回的 `ReadyTime`。
- 生成的命令在通过 `--request` 提供输入时，也会拒绝多余的位置参数。

### 文档
- 补充运维事件、Registry Plugin 上传和镜像卷预热示例。将安装和下载示例更新到
  v0.7.2。

## [0.8.0-preview.2] - 2026-11-03

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 新增 `agr instance lookup <instance-id> [instance-id...]`，支持查询当前地域内
  1～100 个已知实例。可使用位置参数，或通过 `--request` 传入 inline JSON、
  `@file` 或 stdin，并提供文本和 JSON 输出。返回持久化生命周期状态，不查询实时
  容器健康状态；不存在或无权限的实例可能被省略，空结果仍为成功。
- 为 Tool 创建、更新和 fork，以及实例创建和 debug 新增
  `CustomConfiguration.SecurityContext` 支持。可配置 `Privileged` 和
  `Capabilities.Add/Drop`，保留显式的 `Privileged:false`；fork 未指定覆盖值时
  保留源 Tool 的安全配置。

### Bug 修复
- 本版本没有 Bug 修复。

### 文档
- 在 README 和命令帮助中补充实例点查示例、权限要求及结果语义，并将安装示例更新
  到稳定版 v0.7.1。
- 补充安全配置、卷引用和 Tool fork 示例，明确对象或数组的整体替换语义，以及
  未指定安全限制时 API 默认使用 `Privileged:true` 的行为。
- 更新实例超时修改和按访问策略过滤 Tool 列表的 API 说明，并使卷引用说明与
  公开 API 保持一致。

## [0.7.1] - 2026-10-30

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 新增 `agr instance lookup <instance-id> [instance-id...]`，支持查询当前地域内
  1～100 个已知实例。可使用位置参数，或通过 `--request` 传入 inline JSON、
  `@file` 或 stdin，并提供文本和 JSON 输出。返回持久化生命周期状态，不查询实时
  容器健康状态；不存在或无权限的实例可能被省略，空结果仍为成功。
- 为 Tool 创建、更新和 fork，以及实例创建和 debug 新增
  `CustomConfiguration.SecurityContext` 支持。可配置 `Privileged` 和
  `Capabilities.Add/Drop`，保留显式的 `Privileged:false`；fork 未指定覆盖值时
  保留源 Tool 的安全配置。
- 稳定版 Tool 创建和 fork 的 `StorageMounts` 支持引用已有 Volume 或
  VolumeTemplate，可指定卷 ID、卷名称，或模板名称和可选的 `ReuseKey`。
  Volume 和 VolumeTemplate 管理命令仍仅在 preview 中提供。

### Bug 修复
- 本版本没有 Bug 修复。

### 文档
- 在 README 和命令帮助中补充实例点查示例、权限要求及结果语义，并将安装示例更新
  到 v0.7.1。
- 补充安全配置、卷引用和 Tool fork 示例，明确对象或数组的整体替换语义，以及
  未指定安全限制时 API 默认使用 `Privileged:true` 的行为。
- 更新实例超时修改和按访问策略过滤 Tool 列表的 API 说明。

## [0.8.0-preview.1] - 2026-10-16

### 破坏性变更
- Session Space 命令从 `agr session-space ...` 迁移到
  `agr session space ...`，Schema ID 从 `session-space.*` 迁移到
  `session.space.*`。旧路径和 ID 不保留别名，preview 脚本需要更新。
- `agr volume-template create` 现在要求提供 `--volume-name-pattern`（或
  `--request` 中的 `VolumeNamePattern`），与服务端契约一致。卷名称和存储路径
  模式中需包含 `${reuse_key}`。
- 部分已有命令的失败结果会返回不同的 `Failure.Code`、`Failure.Kind` 或退出码。
  依赖这些字段分支的脚本需要更新：
  - `ClientError.NetworkError` 的 `Kind` 由 `error` 改为 `network`，并附带面向网络
    连通性的提示和 `agr explain` 说明；退出码仍为 1。
  - `agr instance mobile connect` 启动失败时，原来返回 `INTERNAL_ERROR`（退出码 1），
    现在保留后台隧道的分类，例如 `PORT_IN_USE`（退出码 2）、`TUNNEL_AUTH_FAILED`
    （退出码 4）、`TUNNEL_READY_TIMEOUT`、`TUNNEL_EXITED` 或云 API 错误码。
  - 在终端中使用 `agr instance login --non-interactive` 时，现在返回
    `TTY_REQUIRED`，不再返回 `CLI_ERROR`；退出码仍为 2。没有 TTY 时，原本就返回
    `TTY_REQUIRED`，行为不变。
  - `agr pre-cache-image-task get` 未提供完整查询条件时返回
    `MISSING_REQUIRED_INPUT`，不再返回 `INVALID_USAGE` 或 `MISSING_REQUIRED_FLAG`；
    退出码仍为 2。
- 未知命令配合 `--help -o json` 时返回 `INVALID_USAGE` 和退出码 2，与文本模式一致，
  不再输出根命令帮助并以退出码 0 结束。需要列出命令时请使用
  `agr --help -o json` 或 `agr schema -o json`。

### 新功能
- 为 Session Space、Session 和 Event 命令新增可读的文本输出，包括详情、表格和
  分页信息。`agr session get` 现在暴露 `--num-recent-events` 和
  `--after-timestamp`；当前 API 响应不含事件列表，读取历史仍需使用
  `agr session event list`。
- 新增 Beta 版沙箱快照命令（`agr instance snapshot create`、`list` 和
  `delete`）。`agr instance create` 现在可以通过 `--source-instance-id` 克隆已有
  实例，或通过 `--snapshot-id` 将 ACTIVE 状态的纯磁盘快照恢复为新实例。
- 为 `agr pre-cache-image-task get` 新增 `--pre-cache-image-id`，可替代镜像
  digest、镜像和镜像仓库类型的组合查询。预热任务 JSON 输出现在会保留服务端返回的
  创建结果中的 `PreCacheImageId`，以及查询结果中的 ID、来源类型、缓存大小、创建
  时间和最近使用时间。
- `--debug` 和 `AGR_DEBUG=1` 现在还会把完整的脱敏调试日志保存到
  `~/.agr/logs/`，并在退出时打印日志路径；`--debug-log <path>` 会开启调试并追加
  写入指定文件。失败信息会保留原始错误原因，并替换已知的凭据值。
- 失败结果新增可选的 `Failure.Details` 上下文，包括阶段、操作、路径、端点、HTTP
  状态码和请求 ID 等，覆盖配置、文件、云 API、代理和移动端隧道错误。
  `agr schema -o json` 现在会在 `GlobalFlags` 中列出全局 flag。

### Bug 修复
- `agr instance mobile connect` 现在会将生效的云 API STS token 和显式指定的
  `--cloud-endpoint` 传给后台隧道进程，修复命令行 `--token` 凭据丢失和端点覆盖
  设置被忽略的问题。
- 修复 `agr credential secret get` 和 `agr credential oauth2 acquire` 的 token
  冲突：业务 WorkloadIdentityToken 改用 `--workload-identity-token`，全局
  `--token` 统一用于云 API STS 认证；仍可通过 `TENCENTCLOUD_TOKEN` 或配置文件中的
  `auth.token` 提供 STS token。
- `agr instance file download` 无法完整写入 stdout 或本地文件时报告失败，不再
  报告成功。
- 配置文件解析错误会报告文件路径、行号和列号。
- 修正 `agr schema` 和 `agr explain` 中 `deployment get`、`deployment list`、
  `volume list`、`volume-template list` 及 Session/Space/Event 读取命令的
  `RequiresAuth: true` 及认证失败码。
- `agr schema` 中 Registry 列表的分页字段改用 JSON Schema 的 `integer` 类型，
  不再使用 `int64`。
- `deployment proxy` 和 `instance proxy` 的失败诊断默认只记录上游 origin，仅在
  `--verbose` 时包含请求路径，避免默认记录携带凭据的请求路径。

### 文档
- 在 README 和 README-zh 中补充快照、恢复与克隆工作流、Session 工作流、Registry
  命令和调试日志排障说明，并将安装示例更新到 v0.7.0。
- 修正 `agr instance delete` 帮助，说明其 TTY 确认和 `--yes` 行为。
- CONTRIBUTING 和 PATCH-VERIFICATION 中的 API patch 验证要求改为按变更影响确定。

## [0.7.0] - 2026-10-16

### 破坏性变更
- 部分已有命令的失败结果会返回不同的 `Failure.Code`、`Failure.Kind` 或退出码。
  依赖这些字段分支的脚本需要更新：
  - `ClientError.NetworkError` 的 `Kind` 由 `error` 改为 `network`，并附带面向网络
    连通性的提示和 `agr explain` 说明；退出码仍为 1。
  - `agr instance mobile connect` 启动失败时，原来返回 `INTERNAL_ERROR`（退出码 1），
    现在保留后台隧道的分类，例如 `PORT_IN_USE`（退出码 2）、`TUNNEL_AUTH_FAILED`
    （退出码 4）、`TUNNEL_READY_TIMEOUT`、`TUNNEL_EXITED` 或云 API 错误码。
  - `agr instance login` 在非交互模式下返回 `TTY_REQUIRED`，不再返回 `CLI_ERROR`；
    退出码仍为 2。
  - `agr pre-cache-image-task get` 未提供完整查询条件时返回
    `MISSING_REQUIRED_INPUT`，不再返回 `INVALID_USAGE` 或 `MISSING_REQUIRED_FLAG`；
    退出码仍为 2。
- 未知命令配合 `--help -o json` 时返回 `INVALID_USAGE` 和退出码 2，与文本模式一致，
  不再输出根命令帮助并以退出码 0 结束。需要列出命令时请使用
  `agr --help -o json` 或 `agr schema -o json`。

### 新功能
- 新增 Registry 生命周期命令，覆盖 Registry、Record、版本、审批决策、远程预览与
  同步、审计日志和 Skill 包传输 URL。
- 新增 Session 命令，覆盖会话空间（`agr session space`）、会话以及事件追加与查询，
  支持过滤、分页、结构化事件载荷和可读的文本输出。
- 新增 Beta 版沙箱快照命令（`agr instance snapshot create`、`list` 和
  `delete`）。`agr instance create` 现在可以通过 `--source-instance-id` 克隆已有
  实例，或通过 `--snapshot-id` 将 ACTIVE 状态的纯磁盘快照恢复为新实例。
- 为 `agr pre-cache-image-task get` 新增 `--pre-cache-image-id`，可替代镜像
  digest、镜像和镜像仓库类型的组合查询。
- `--debug` 和 `AGR_DEBUG=1` 现在还会把完整的脱敏调试日志保存到
  `~/.agr/logs/`，并在退出时打印日志路径；`--debug-log <path>` 会开启调试并追加
  写入指定文件。失败信息会保留原始错误原因，并替换已知的凭据值。
- 失败结果新增可选的 `Failure.Details` 上下文，包括阶段、操作、路径、端点、HTTP
  状态码和请求 ID 等，覆盖配置、文件、云 API、代理和移动端隧道错误。
  `agr schema -o json` 现在会在 `GlobalFlags` 中列出全局 flag。

### Bug 修复
- 修复 `agr credential secret get` 和 `agr credential oauth2 acquire` 的 token
  冲突：业务 WorkloadIdentityToken 改用 `--workload-identity-token`，全局
  `--token` 统一用于云 API STS 认证；仍可通过 `TENCENTCLOUD_TOKEN` 或配置文件中的
  `auth.token` 提供 STS token。
- `agr instance file download` 无法完整写入 stdout 或本地文件时报告失败，不再
  报告成功。
- 配置文件解析错误会报告文件路径、行号和列号。
- 修正 `agr schema` 和 `agr explain` 中 `deployment get` 与 `deployment list`
  的 `RequiresAuth: true` 及认证失败码。
- `deployment proxy` 和 `instance proxy` 的失败诊断默认只记录上游 origin，仅在
  `--verbose` 时包含请求路径，避免默认记录携带凭据的请求路径。

### 文档
- 在 README 和 README-zh 中补充快照、恢复与克隆工作流、Session 工作流、Registry
  命令和调试日志排障说明，并将安装示例更新到 v0.7.0。
- 修正 `agr instance delete` 帮助，说明其 TTY 确认和 `--yes` 行为。
- CONTRIBUTING 和 PATCH-VERIFICATION 中的 API patch 验证要求改为按变更影响确定。

## [0.7.0-preview.1] - 2026-09-18

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 新增 Session Space 和 Session 生命周期命令，包括事件追加与查询、过滤、分页和
  结构化事件载荷。
- 新增 Registry 生命周期命令，覆盖 Registry、Record、版本、审批决策、远程预览与
  同步、审计日志和 Skill 包传输 URL。
- 新增 Volume 和 VolumeTemplate 生命周期命令，支持 COS 与 CFS 存储，并支持为
  沙箱 Tool 挂载直接卷和模板派生卷；fork Tool 时会保留挂载配置。

### Bug 修复
- 本版本没有 Bug 修复。

### 文档
- 本版本没有文档变更。

## [0.6.7] - 2026-09-18

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 为 Tool 创建、更新和 fork 流程新增 `--computer-configuration`，支持
  WAA 和 OSWorld 配置，并在 get、list 与 fork 过程中完整保留相关配置。
- 为 `agr instance list` 新增 `--max-results`、`--next-token` 和
  `--need-total-count` token 分页能力，并将返回游标统一输出为
  `Pagination.NextCursor`。
- 支持从同一源码分支构建相互隔离的 stable 和 preview 发布通道；
  `agr version -o json` 现在会报告二进制通道，稳定版继续维护 `latest`
  和 Homebrew 分发。

### Bug 修复
- 修正机器可读命令 Schema，使用 JSON Schema 风格的 `array` 和
  `integer` 属性类型，并保持 API 请求字段与 CLI flag 同步。
- 修正 Instance metadata 帮助和示例，使用服务端支持的 `Name` 和
  `Value` 字段。

### 文档
- 补充 API patch 验证流程，以及 stable/preview 贡献与发布工作流说明。

## [0.6.6] - 2026-08-27

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 基于官方 AGS API 元数据新增 `agr deployment create`、`get`、`list`、
  `update` 和 `delete` 命令，提供易读的文本输出、适合脚本使用的完整 JSON
  响应、列表过滤，以及删除时可选的等待能力。
- 新增 `agr deployment proxy`，用于在本地调试 HTTP、SSE 和 WebSocket；
  支持本地到远端端口映射、按需刷新 Token，以及在进程内发现、复用和轮换
  亲和会话。

### Bug 修复
- 本版本没有 Bug 修复。

### 文档
- 在 README 和 README-zh 中补充 Deployment 创建、更新、过滤、删除和本地
  代理的实用说明。

## [0.6.5] - 2026-08-21

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 本版本没有新功能。

### Bug 修复
- 修正机器可读命令 Schema：将更新操作标记为变更操作、将工作流命令标记为
  需要认证、允许镜像预缓存命令使用自定义镜像仓库，并让 JSON Schema 暴露与
  命令帮助一致的示例。
- `agr instance debug` 现在复用实例创建的生命周期策略；遇到已知终态时返回
  结构化等待错误，不再持续轮询到超时，并在清理临时资源后提供可执行的重试提示。
- 使 `agr instance list --filters` 的状态帮助与当前持久化状态保持一致，并说明
  派生状态 `UNHEALTHY` 的独立过滤要求和分页行为。

### 文档
- 本版本没有文档变更。

## [0.6.4] - 2026-08-06

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 新增 `agr identity` 和 `agr credential` 命令组，提供 17 个工作流命令，
  用于管理工作负载身份、访问令牌、凭证提供方、托管密钥和 OAuth2 授权。
- 为实例和工具生命周期命令（包括删除）新增面向具体操作的 `--wait`；等待过程
  按后端状态判断最终结果，明确报告失败或被其他状态抢占的操作，并在遇到陌生状态
  超时时附带诊断信息。
- 新增 `agr update` 和带 24 小时缓存的非阻塞后台更新检查；交互式文本命令可在
  不延迟正常执行、不污染 JSON 输出的前提下提示新版本。
- 在交互式文本终端中创建实例和工具时显示进度动画，同时保持 JSON、重定向和
  非交互输出干净。
- 新增统一错误分类，为可操作错误提供内联修复命令和
  `agr explain <CODE>` 指引。
- 刷新 AGS API 元数据，新增 `instance pause --memory` 和
  `instance resume --timeout`，并扩充存储类型、工具类型和自定义镜像仓库帮助。

### Bug 修复
- 当 `/usr/local/bin` 不可写时安装到 `$HOME/.local/bin`，同时遵循
  `INSTALL_DIR`，避免在非 root 环境中隐式调用 `sudo`。
- `instance pause` 现在报告接口实际返回的状态，不再始终声称实例已暂停。

### 文档
- 在 README 和 README-zh 中说明非 root 安装回退行为及对应的 `PATH` 配置。

## [0.6.3] - 2026-07-15

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 为 `agr instance delete` 和 `agr tool delete` 增加删除保护：交互式终端现在会先列出目标资源并请求确认，新增 `--dry-run` 预览删除内容，以及 `--yes`/`-y` 跳过确认；现有非交互流程仍无需确认。
- 支持通过 `brew install TencentCloudAgentRuntime/tap/agr-cli` 使用官方 Homebrew Tap，正式版本发布后会自动触发 Formula 校验和更新。
- 强化 CI：增加 GitHub Actions workflow lint、聚合 `CI Gate`，并在 Linux 和 macOS 上运行单元测试。

### Bug 修复
- 构建完全静态链接的 Linux release 二进制，避免在 Tencent Linux、CentOS 7/8 等较旧发行版上出现 `GLIBC_2.34 not found`。
- 移除 release 流水线中重复的 COS 直传步骤，统一由 GitHub release webhook 同步 COS，避免 GitHub Release 已成功但后续重复上传失败导致流水线整体报错。
- 在 live 生命周期测试中等待实例真正进入 `PAUSED` 后再执行恢复，消除 pause/resume 竞态。

### 文档
- 在 README 和 README-zh 中补充官方 Homebrew Tap 安装命令。
- 在中英文贡献指南中说明 `CI Gate` 和 `gitleaks` 是必需状态检查。

## [0.6.2] - 2026-06-12

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 为移动实例的 ADB tunnel 新增健康检测和自动恢复能力。不可达的 tunnel 现在会进入 degraded 状态，`mobile list` 会显示真实 tunnel 状态，`mobile list --prune` 可以清理不可达的 tunnel 记录。
- 新增 AGR CLI official 下载源 `https://dl.tencentags.com/agr-cli`，一键安装脚本默认使用该下载源，并可通过 `AGR_DOWNLOAD_MIRROR=github` 回退到 GitHub Releases。
- Release 流水线会将版本产物发布到 official 下载源，包括版本目录下的产物，以及 `latest/install.sh` 和 `latest/VERSION` 指针。

### Bug 修复
- 修复网络中断、沙箱 sleep/wake 或远端 adbd 重启后 ADB tunnel 可能挂起的问题；现在会关闭陈旧的本地 TCP 连接，让 ADB 以新的协议握手重新连接。
- 从上游 tccli API 定义同步 `api/ags/v20250920/api.json`。

### 文档
- 更新 README 和 README-zh 的安装说明，默认使用 official 下载源。

## [0.6.1] - 2026-06-05

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 本次发布无新功能。

### Bug 修复
- 修复 `agr instance debug` JSON flags（`--mount-options`、`--metadata`、`--custom-configuration`）现在正确支持 `@file` 和 `-`（标准输入）。
- 修复 `agr instance debug` 文本输出中 `ToolID` 字段显示错误（显示输入的 flag 值而非新建的 debug tool ID）。
- 修复 `agr instance debug --tool-name` 使用了错误的 API 字段名，现在正确使用 `Filters` 查询。
- 修复 `agr instance debug` 传入无效 JSON 时显示 `internal error`，现在显示 `INVALID_JSON_FLAG` 并附带明确提示。
- 修复 `agr instance login` 传入不存在的实例 ID 时显示 `internal error`，现在正确显示 `INSTANCE_NOT_FOUND`。
- 修复 README 手动安装命令中文件名版本号错误（`agr-0.5.0-*` 应为 `agr-0.6.1-*`）。

### 文档
- 更新 README 中 `agr instance debug` 示例，使用 `--tool-id`/`--tool-name` flag 并移除不存在的 `--debug-tool-name` flag。

## [0.6.0] - 2026-06-02

### 破坏性变更
- 本版本没有破坏性变更。

### 新功能
- 通过 `--token`、`TENCENTCLOUD_TOKEN` 和 `[auth].token` 支持腾讯云 STS 临时凭证认证。
- `agr instance debug --tool-id <id>` — 基于现有沙箱工具创建临时 Debug Tool，自动挂载 envd 镜像并等待就绪后启动实例。
- `agr tool fork <source-tool-id> --tool-name <new-name>` — 通过复制现有工具的可创建配置来新建工具，支持 flag 覆盖。
- `agr instance list --all` — 自动翻页获取当前 region 的所有实例，输出中包含 region 信息。
- 复杂 flag（`--filters`、`--tags`、`--network-configuration`、`--storage-mounts` 等）在 help 中新增 Format、Values 和 Examples 说明。
- 命令 help 新增分组 `Example - ...:` 示例区块，`agr schema` 也暴露命令示例及复杂 flag 的格式/示例/取值元数据。

### Bug 修复
- 服务端错误现在在 CLI 输出中同时显示 `RequestId`、`Code` 和 `Message`，便于联系腾讯云支持时快速定位问题。
- `agr instance login` 现在明确报告 PTY/envd 数据面会话失败，不再将其折叠为通用内部错误；用户输入 `exit` 时命令会透传远端 shell 的退出码，不再渲染错误信息（与 `ssh` 行为一致）。
- `agr version` 现在能从 Go module 伪版本中提取 commit hash 和构建时间（适用于 `go install @latest` 安装的二进制），并对 `go install <module>@<tag>` 构建的二进制显示 `n/a (go install)` 而非 `unknown`。
- `agr instance file upload`/`download` 收到 flag 格式路径参数时，错误提示改为具体的 positional 用法说明。
- `agr tool fork` 和 `agr instance debug` 在复制工具时过滤掉 `qcs` 前缀的内部标签。
- `agr schema instance.debug` 的元数据（`Mutation`、`CreatesResource`、`RequiresAuth`）现在正确返回 `true`。

### 文档
- 更新安装文档，推荐使用预编译 release 二进制，并说明 `go install` 构建的版本元数据行为。

## [0.5.1] - 2026-05-29

### 破坏性变更
- 本版本没有破坏性变更。

### 新增
- 新增一键安装脚本（`install.sh`），并将其包含在 release artifacts 中。

### 修复
- 本版本没有 BugFix。

### 文档
- 新增 Linux、macOS 和 Windows 的分平台安装说明。

## [0.5.0] - 2026-05-22

### 破坏性变更
- 0.5.0 相比 0.4.0 并不向后兼容。命令组织、flag 集合、request
  输入方式以及机器可读输出契约都在这一版里发生了明显变化。
- 现有 shell 脚本、封装层、CI 调用和任何依赖 `agr` 的自动化，
  升级前都需要重新检查。
- 如果你消费 JSON 或 NDJSON 输出，也应当基于新的
  `agr.v1` / `agr.events.v1` 契约重新验证解析逻辑。

### 新增
- CLI 被重新整理为更清晰的资源导向命令树，同时补齐了更一致的
  help 文案和机器可读命令元数据。
- 新增一组更适合日常使用的辅助命令：
  `agr schema`、`agr doctor`、`agr explain`、
  `agr config {show,set,path}`。
- `agr instance code run` 与 `agr instance exec` 新增临时沙箱工作流，
  支持 `--create-temp-instance`、清理策略控制，以及 JSON 输出中的
  `Data.ExecutionContext` 生命周期描述。
- 新增原始控制面 escape hatch `agr api call <Action> --request ...`，
  方便高级调试和未映射能力访问。
- 控制面 endpoint（`--cloud-endpoint`）与数据面 domain（`--domain`）
  的职责现在更加清晰分离。
- CLI 的 JSON 输出与流式行为整体更加一致，失败信息和执行上下文也更丰富。

### 修复
- 本版本没有 BugFix。

### 文档
- 更新 README 和 changelog，补充 `agr` 命令表面、`0.5.0` 迁移说明
  以及更新后的 quick start 指引。
- 迁移现有自动化时，建议优先参考 `agr --help` 和
  `agr schema <command> -o json`。

## [0.4.0] - 2026-04-28

### 新增
- `Instance` 类型新增后端无关的 `Secure` 标识（Cloud 后端：`Secure = AuthMode != "NONE"`；E2B 后端：`Secure = envdAccessToken != ""`）；当实例不安全（无需 token）时，`ags instance login` 会跳过访问令牌的获取，并省略 `X-Access-Token` 请求头与 webshell URL 中的 `access_token` 查询参数，`ags instance create` 也不再因缓存令牌失败而报警告
- 为 `ags instance create` / `ags instance start` 新增 `--auth-mode` 参数，取值 `DEFAULT`、`TOKEN`、`NONE`、`PUBLIC`；云端后端直接透传为 `AuthMode`，E2B 后端会自动转换为 `secure` + `network.allowPublicTraffic` 两个请求字段

### 变更
- 升级腾讯云 SDK（`tencentcloud-sdk-go/tencentcloud/ags` 与 `common`）至 v1.3.87，以获得沙箱实例新增的 `AuthMode` 字段

### 修复
- 修复 `mobile connect` 仅显示通用错误 "tunnel process exited without ready message" 而非实际错误信息的问题；daemon 子进程现在通过 stdout 发送错误详情，使父进程能向用户展示真实错误原因

## [0.3.1] - 2026-03-18

### 修复
- 将隧道子进程 stderr 重定向到 `~/.ags/tunnel-<id>.log`，防止后台重连日志污染用户终端
- 添加最大连续拨号失败次数限制，在沙箱已删除或 token 过期时停止无限重连
- 重连同一沙箱时先断开旧 ADB 地址，防止出现过期的离线设备
- `adb connect` 后等待 ADB 协议握手完成，避免首次执行命令时出现 "error: closed" 错误
- 移除 `mobile list` 中的 TCP 端口探测，防止抢占活跃 ADB 会话；改用基于 PID 的僵尸进程检测

## [0.3.0] - 2026-03-17

### 新增
- 新增 `mobile` 命令组（`ags mobile`），包含 `connect`、`disconnect`、`list`、`adb`、`tunnel` 子命令，通过加密 WebSocket 隧道安全访问远程 Android 沙箱的 ADB
- 为 `instance login` 命令添加 `--mode` 参数，支持 `pty`（默认）和 `webshell` 两种模式；PTY 模式在当前终端中直接开启原生终端会话，无需浏览器或 ttyd 二进制文件
- 新增移动端 ADB 命令的中英文文档

### 修复
- 修复 `instance create --tool-id` 未传递给 Cloud 后端 API 的问题；现在指定 ToolID 时优先使用 ToolID 而非 ToolName

## [0.2.1] - 2026-03-13

### 变更
- 扩展支持的工具类型，从 `code-interpreter` 和 `browser` 扩展为同时支持 `mobile`、`osworld`、`custom`、`swebench`

## [0.2.0] - 2026-03-09

### 新增
- 为 `exec`、`file` 和 `instance login` 命令添加 `--user` 参数，支持指定数据面操作的用户身份（默认值: "user"）
- 在 config.toml 中添加 `sandbox.default_user` 配置项，支持全局设置默认用户
- 新增顶层统一配置字段 `region`、`domain`、`internal`，替代后端特定的重复配置
- 新增全局 CLI 参数 `--region`、`--domain`、`--internal`
- 新增环境变量 `AGS_REGION`、`AGS_DOMAIN`、`AGS_INTERNAL`
- 新增独立配置参考文档（`docs/ags-config.md`）

### 变更
- 统一 region/domain/internal 配置：所有数据面和控制面操作现在从顶层配置字段读取，不再分别从 `[e2b]` 或 `[cloud]` 段获取
- 控制面客户端（`CloudControlPlane`、`E2BControlPlane`）现使用统一配置的 region 和 domain
- 在配置解析阶段将 `internal` 标志归一化到 `domain` 中：当 `internal=true` 时，domain 自动加上 `internal.` 前缀（如 `internal.tencentags.com`），确保 E2B 和 Cloud 后端的 endpoint 拼接一致

### 废弃
- 配置字段 `e2b.region`、`e2b.domain`、`cloud.region`、`cloud.internal` 已废弃，请使用顶层 `region`、`domain`、`internal`
- CLI 参数 `--e2b-region`、`--e2b-domain`、`--cloud-region`、`--cloud-internal` 已废弃，请使用 `--region`、`--domain`、`--internal`
- 环境变量 `AGS_E2B_REGION`、`AGS_E2B_DOMAIN`、`AGS_CLOUD_REGION`、`AGS_CLOUD_INTERNAL` 已废弃，请使用 `AGS_REGION`、`AGS_DOMAIN`、`AGS_INTERNAL`

## [0.1.2] - 2026-02-11

### 变更
- E2B 后端现支持通过 GET /sandboxes/{id} 获取 token，不再限制 token 仅在创建实例时可用
- 统一 Cloud 和 E2B 两种后端在 token 缓存缺失时的恢复逻辑

## [0.1.1] - 2026-01-20

### 变更
- 分离控制面和数据面，添加 token 缓存机制

## [0.1.0] - 2026-01-16

### 新增
- 初始发布
- 更新模块路径为 github.com/TencentCloudAgentRuntime/ags-cli
- 将所有 git.woa.com 引用替换为 github.com/TencentCloudAgentRuntime/ags-go-sdk v0.0.10
