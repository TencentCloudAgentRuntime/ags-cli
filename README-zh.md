# AGR CLI

[English](README.md)

AGR CLI 是腾讯云 Agent Runtime（AGR）的命令行工具，用于管理 Deployment、实例、工具、API Key 与数据面操作；安装后的命令名为 `agr`。针对 AI 编码助手，仓库同时提供内置 stdio [MCP 服务器](#mcp-服务器)（`agr mcp serve`）与原生 [Agent Skill](#agent-skill)（`skills/tencent-ags`）。

## 安装

所有安装方式每个平台只提供一个 `agr` 二进制，默认以 `stable` 模式运行；
如需启用预览功能，请参阅[启用预览命令和字段](#启用预览命令和字段)。

### Homebrew（macOS / Linux）

```bash
brew install TencentCloudAgentRuntime/tap/agr-cli
```

### 一键安装（macOS / Linux）

默认使用 official 下载源：

```bash
curl -fsSL https://dl.tencentags.com/agr-cli/latest/install.sh | sh
```

安装器会优先使用可写的 `/usr/local/bin`；在无 root 权限的环境中，会自动回退到
`$HOME/.local/bin`，且不会调用 `sudo`。如果所选目录不在 `PATH` 中，安装器会输出
相应的添加命令。

如需明确指定其他可写目录：

```bash
curl -fsSL https://dl.tencentags.com/agr-cli/latest/install.sh | INSTALL_DIR="$HOME/bin" sh
```

安装指定版本：

```bash
curl -fsSL https://dl.tencentags.com/agr-cli/latest/install.sh | VERSION=v0.10.0 sh
```

使用 GitHub Releases 作为备用下载源：

```bash
curl -fsSL https://github.com/TencentCloudAgentRuntime/ags-cli/releases/latest/download/install.sh | AGR_DOWNLOAD_MIRROR=github sh
```

### 手动下载二进制文件

从 [GitHub Releases](https://github.com/TencentCloudAgentRuntime/ags-cli/releases) 下载最新版本并手动安装。

将 `VERSION` 设置为目标版本号（如 `0.10.0`）：

**macOS（Apple Silicon）**

```bash
VERSION=0.10.0
curl -fLO https://github.com/TencentCloudAgentRuntime/ags-cli/releases/download/v${VERSION}/agr-${VERSION}-darwin-arm64.tar.gz
tar xzf agr-${VERSION}-darwin-arm64.tar.gz
sudo mv agr /usr/local/bin/agr
rm agr-${VERSION}-darwin-arm64.tar.gz
```

**macOS（Intel）**

```bash
VERSION=0.10.0
curl -fLO https://github.com/TencentCloudAgentRuntime/ags-cli/releases/download/v${VERSION}/agr-${VERSION}-darwin-amd64.tar.gz
tar xzf agr-${VERSION}-darwin-amd64.tar.gz
sudo mv agr /usr/local/bin/agr
rm agr-${VERSION}-darwin-amd64.tar.gz
```

**Linux（x86_64）**

```bash
VERSION=0.10.0
curl -fLO https://github.com/TencentCloudAgentRuntime/ags-cli/releases/download/v${VERSION}/agr-${VERSION}-linux-amd64.tar.gz
tar xzf agr-${VERSION}-linux-amd64.tar.gz
sudo mv agr /usr/local/bin/agr
rm agr-${VERSION}-linux-amd64.tar.gz
```

**Linux（ARM64）**

```bash
VERSION=0.10.0
curl -fLO https://github.com/TencentCloudAgentRuntime/ags-cli/releases/download/v${VERSION}/agr-${VERSION}-linux-arm64.tar.gz
tar xzf agr-${VERSION}-linux-arm64.tar.gz
sudo mv agr /usr/local/bin/agr
rm agr-${VERSION}-linux-arm64.tar.gz
```

**Windows（x86_64）— PowerShell**

```powershell
$VERSION = "0.10.0"
Invoke-WebRequest -Uri "https://github.com/TencentCloudAgentRuntime/ags-cli/releases/download/v${VERSION}/agr-${VERSION}-windows-amd64.zip" -OutFile "agr-${VERSION}-windows-amd64.zip"
Expand-Archive "agr-${VERSION}-windows-amd64.zip" -DestinationPath .
Move-Item agr.exe "$env:USERPROFILE\bin\agr.exe"
Remove-Item "agr-${VERSION}-windows-amd64.zip"
```

> 请确保 `$env:USERPROFILE\bin` 在 `PATH` 中。

### 校验下载文件

```bash
VERSION=0.10.0
curl -fLO https://github.com/TencentCloudAgentRuntime/ags-cli/releases/download/v${VERSION}/checksums.txt
shasum -a 256 -c checksums.txt --ignore-missing
```

### 从源码构建

```bash
git clone https://github.com/TencentCloudAgentRuntime/ags-cli.git
cd ags-cli
make build
sudo cp agr /usr/local/bin/agr
```

或安装到 `$GOPATH/bin`（带版本元信息）：

```bash
make go-install
```

### 使用 `go install`

```bash
go install github.com/TencentCloudAgentRuntime/ags-cli/cmd/agr@latest
```

### 验证安装

```bash
agr version
```

安装后的命令名为 `agr`。

> **注意：** 通过 `go install @tag` 安装的二进制在 `agr version` 中会显示
> `commit: n/a (go install)` 和 `built: n/a (go install)`：Go 不会为模块缓存
> 构建注入 VCS 元数据。若需完整 commit 哈希和构建时间，请使用 `make build`
> 或下载预编译发布包。

## 启用预览命令和字段

### 单一二进制，默认 stable

自 `v0.9.0` 起，stable 与 preview 共用每个平台的一个 `agr` 二进制，无需单独
下载或构建预览版。即使安装的是 GitHub 预发布版（如 `vX.Y.Z-preview.N`），默认也
以 `stable` 模式启动。稳定模式的 `--help`、`agr schema` 和 Shell 补全均不展示
实验性命令和字段；使用它们会收到普通的未知命令、参数或字段错误，不会提示如何启用。

### 如何启用、验证与关闭

**仅**通过环境变量 `AGR_UNSTABLE_PREVIEW` 启用预览：设为 `1` 启用，设为 `0`、
空字符串（`""`）或取消设置则回到 `stable`（未设置或为空时默认为 `stable`）。
另接受 Go 的 `strconv.ParseBool` 可解析的其它布尔字符串。无效值失败并返回
`INVALID_CONFIG`（退出码 2）。`AGR_UNSTABLE_PREVIEW` 无效期间，可直接调用恢复类
命令（`agr explain`、`agr init`、`agr config ...`）并在 stable 命令树上运行；
其它命令（含 `agr version` 与 `--help`，即使在恢复类命令上）仍以
`INVALID_CONFIG`（退出码 2）失败。

单次调用（macOS / Linux）：

```bash
AGR_UNSTABLE_PREVIEW=1 agr --help
AGR_UNSTABLE_PREVIEW=1 agr schema harness.create -o json
```

当前 Shell 会话（macOS / Linux）：

```bash
export AGR_UNSTABLE_PREVIEW=1
agr version -o json --jq '.Data.Channel'
# 回到 stable 模式：
unset AGR_UNSTABLE_PREVIEW   # 或 export AGR_UNSTABLE_PREVIEW=0
```

Windows PowerShell：

```powershell
$env:AGR_UNSTABLE_PREVIEW = "1"
agr version -o json --jq '.Data.Channel'
# 回到 stable 模式：
Remove-Item Env:AGR_UNSTABLE_PREVIEW   # 或 $env:AGR_UNSTABLE_PREVIEW = "0"
```

### 预览模式包含的内容

仅预览可用的命令组：

- **托管 Harness 与模型提供方：** `agr harness ...`、`agr model-provider ...`
  — 参见 [Harness 使用流程](HARNESS-zh.md)。
- **卷与卷模板：** `agr volume ...`、`agr volume-template ...`。

稳定命令上仅预览可用的 flag 与字段：

- 沙箱保活 / 自动暂停 / 自动恢复（`tool create|update|fork` 与
  `instance create|update` 上的 `--keepalive-configuration` 及其嵌套成员
  `KeepaliveConfiguration.KeepaliveMode`、`KeepaliveConfiguration.KeepaliveTimeout`，
  以及 `--auto-pause`、`--auto-resume`）。
- CLS 日志格式（`tool create|update|fork` 上的 `LogConfiguration.ContentFormat`）。

执行 `AGR_UNSTABLE_PREVIEW=1 agr --help` 可列出顶层命令组；执行
`AGR_UNSTABLE_PREVIEW=1 agr <command> --help` 或
`AGR_UNSTABLE_PREVIEW=1 agr schema -o json` 可查看子命令、flag 与字段。

### 运行时提示与稳定性

预览功能不提供稳定性 SLA。启用预览后，即使调用稳定命令，文本模式也会向 stderr
输出一次 `[PREVIEW]` 提示，Shell 补全除外。JSON 输出会将 `Meta.Channel` 设为
`"preview"`，并在 `--jq` 过滤前于 `Warnings` 中附加提示；JSON 与 NDJSON 不向
stderr 输出文本提示。控制面请求使用
`User-Agent: agr-cli/<version> (preview)`。

## 前置条件

1. [腾讯云](https://cloud.tencent.com/) 账号
2. 已开通 AGR（Agent Runtime）服务
3. API 凭据（SecretID / SecretKey）— 在 [访问管理控制台](https://console.cloud.tencent.com/cam/capi) 获取

## 初始化 CLI 凭据

```bash
export TENCENTCLOUD_SECRET_ID="your-secret-id"
export TENCENTCLOUD_SECRET_KEY="your-secret-key"

agr init \
  --secret-id "$TENCENTCLOUD_SECRET_ID" \
  --secret-key "$TENCENTCLOUD_SECRET_KEY"
```

`agr init` 只写本机 CLI 配置，不创建远端资源。

## 快速开始

```bash
export TENCENTCLOUD_SECRET_ID="your-secret-id"
export TENCENTCLOUD_SECRET_KEY="your-secret-key"

agr init \
  --secret-id "$TENCENTCLOUD_SECRET_ID" \
  --secret-key "$TENCENTCLOUD_SECRET_KEY"

tool_name="quickstart-code-$(date +%s)-$$"
tool_id=$(agr tool create \
  --tool-name "$tool_name" \
  --tool-type code-interpreter \
  --network-configuration '{"NetworkMode":"SANDBOX"}' \
  -o json --jq '.Data.ToolId')

instance_id=$(agr instance create --tool-id "$tool_id" -o json --jq '.Data.InstanceId')
agr instance code run "$instance_id" -c "print('Hello, World!')"
agr instance delete "$instance_id" --ignore-not-found
agr tool delete "$tool_id" || true
```

示例会先生成一个唯一的工具名，因为同一 AppId 下工具名称必须唯一。

## 临时沙箱工作流

`agr instance code run` 与 `agr instance exec` 接受
`--create-temp-instance`：仅为本次执行创建一个临时沙箱并自动清理。
这里引用的工具必须事先存在，请先用 `agr tool create` 创建，再传
`--tool-name` 或 `--tool-id`：

```bash
# 创建临时实例，运行片段，结束后总是删除（cleanup=always 是默认值）
agr instance code run \
  --create-temp-instance \
  --tool-id "$tool_id" \
  -c "print('hello')"

# 同样的工作流，但保留临时实例（用于排错）
agr instance exec \
  --create-temp-instance \
  --tool-id "$tool_id" \
  --cleanup never \
  -- python -V
```

`--cleanup` 接受 `always`（默认）、`success`、`never` 三种取值。
若需要在执行结束后保留临时实例，使用 `--cleanup never`；
**不存在 `--keep-temp-instance` 标志**。

`-o json` 时，响应包含 `Data.ExecutionContext.SandboxInstanceId`、
`Data.ExecutionContext.TemporarySandboxInstance` 与
`Data.ExecutionContext.Cleanup`，方便脚本检查工作流。

## 沙箱保活与日志格式（preview）

用 `AGR_UNSTABLE_PREVIEW=1` 启用这些参数。stable 模式下帮助不会展示它们，请求也不会发送它们。

Tool 提供默认保活配置，实例按成员覆盖。未显式覆盖的成员依次继承实例值、Tool 当前值、
平台默认值（`REQUEST` / `10m`）。CLI 不施加任何默认：省略 flag 即不发送，显式 `{}` 表示
空覆盖，显式 `--auto-pause=false` 会发送 `false`，不会被当作零值丢弃。

```bash
# Tool 默认值：请求期间续期，600 秒。
AGR_UNSTABLE_PREVIEW=1 agr tool create -n my-tool -t code-interpreter \
  --network-configuration '{"NetworkMode":"SANDBOX"}' \
  --keepalive-configuration '{"KeepaliveMode":"REQUEST","KeepaliveTimeout":"600s"}' \
  --auto-pause --auto-resume -o text

# 实例覆盖：只改时长，并显式关闭自动暂停。
AGR_UNSTABLE_PREVIEW=1 agr instance create --tool-id sdt-xxxx --timeout 30m \
  --keepalive-configuration '{"KeepaliveTimeout":"5m"}' --auto-pause=false -o json

# 之后修改 Tool 默认值；未覆盖该成员的实例会跟随新值。
AGR_UNSTABLE_PREVIEW=1 agr tool update sdt-xxxx --keepalive-configuration '{"KeepaliveMode":"MIXED","KeepaliveTimeout":"900s"}'
AGR_UNSTABLE_PREVIEW=1 agr instance update ins-xxxx --auto-resume=false -o json

# 读回已保存的值（实例 > Tool > 平台默认）。
AGR_UNSTABLE_PREVIEW=1 agr tool get sdt-xxxx -o json
AGR_UNSTABLE_PREVIEW=1 agr instance list --tool-id sdt-xxxx -o text
```

`KeepaliveTimeout` 是保活续期窗口，取值为 120～1800 秒（含边界），平台默认 10m（600 秒）。
请使用带单位的整秒时长，例如 `120s`、`2m`、`299s` 或 `1800s`，服务端会原样回显。
该窗口与限制沙箱存活时长的 `--default-timeout` / `--timeout` 无关。
枚举与时长由服务端校验，越界或未知值会被拒绝。`--auto-pause` 决定实例到期时暂停还是停止。
`--auto-resume` 允许数据面访问自动恢复已暂停的实例。

`tool fork` 省略 `--keepalive-configuration` 时会复制源 Tool 的配置。传入 JSON 会替换
整个对象，请带上所有需要保留的成员。传入 `{}` 会将配置替换为空对象。

`tool create --log-configuration` 可在 `CLSConfig` 之外接受 `ContentFormat` 成员：

```bash
AGR_UNSTABLE_PREVIEW=1 agr tool create -n logs-tool -t custom \
  --network-configuration '{"NetworkMode":"PUBLIC"}' \
  --custom-configuration '{"Image":"<registry>/<image>:<tag>","ImageRegistryType":"personal","Command":["<entrypoint>"]}' \
  --role-arn '<role-arn>' \
  --log-configuration '{"CLSConfig":{"TopicId":"<cls-topic-id>"},"ContentFormat":"auto"}' -o text
```

CLS 日志目前只接受 `custom` 类型：在内置类型（`code-interpreter`、`browser` 等）上传
`CLSConfig` 会被服务端以 `InvalidParameter` 拒绝（“LogConfiguration with CLSConfig is
only supported for custom sandbox type for now”），因此还需要提供自定义配置。该自定义
配置必须给出启动命令：省略 `Command` 会被服务端以 `MissingParameter`
（“CustomConfiguration.Command is required”）拒绝。服务端接受的配置也可能停在 `FAILED`
（`FailedOperation.DependencyUnavailable`）；请按账号里已经在运行的 custom 工具的形状来
写：`Command` 拉起沙箱 agent，并把该 agent 的 `/health` 同时声明为探针和端口。

CLS 主题需要带公网出向的网络模式：日志 sidecar 在该网络下无法访问 CLS，服务端会以
`InvalidParameterValue.CLSConfig` 拒绝 `SANDBOX` 加 `CLSConfig` 的组合。要投递日志的
Tool 请用 `PUBLIC` 或其它有出向的模式；只需要沙箱网络时继续用 `SANDBOX`。

`raw` 保留原始日志行；`auto` 提取第一层 JSON 对象或完整的 logfmt 行，无法完整提取时整条
回退为原始内容。取值大小写不敏感、存储为小写；省略该成员或传空字符串都保持 `raw`，
`auto` 需要有效的 `CLSConfig.TopicId`。日志正文处理由服务端完成，CLI 不解析日志。
稳定版与预览版均可用 `agr tool update <tool-id> --log-configuration ...` 更新
`CLSConfig` 与 `LogSources`；`LogConfiguration.ContentFormat` 仅在
`AGR_UNSTABLE_PREVIEW=1` 时可在 update 中设置。`tool fork` 会复制该配置并支持同样的覆盖 flag。

## 按 ID 点查实例

已知实例 ID 时，使用 `instance lookup` 查询当前地域内的 1～100 个实例：

```bash
agr instance lookup ins-xxxx ins-yyyy -o text
agr instance lookup ins-xxxx ins-yyyy -o json --jq '.Data.InstanceSet[] | {InstanceId, Status}'
```

启用实时健康观测时，`SandboxInstance.Status` 可能返回 `UNHEALTHY`。
实时观测未启用或不可用时，点查返回持久化生命周期状态。响应不分页，也不统计总数。
结果顺序和重复 ID 的处理由服务端决定，CLI 保留服务端返回顺序。
不存在、已删除或无权限的实例会被省略，空结果仍为成功；请求必须提供至少一个 ID。
调用者需要 `DescribeSandboxInstances` 权限。
也可以通过 `--request` 传入 inline JSON、`@file` 或 `-`（stdin），
但不能与位置参数 ID 混用。

## 实例列表的筛选和分页

```bash
agr instance list --filters '[{"Name":"Status","Values":["RUNNING","UNHEALTHY"]}]' --max-results 50 --need-total-count -o json
agr instance list --filters '[{"Name":"Status","Values":["UNHEALTHY"]}]'
```

`Status` 条件包含 `RUNNING` 时，去掉 `UNHEALTHY` 后，筛选结果、分页和总数等价。
该规则适用于 `--offset`/`--limit` 和 `--max-results`/`--next-token`。
单独查询 `UNHEALTHY` 时，服务端忽略 `--offset`/`--limit`，且不支持令牌分页。
将 `UNHEALTHY` 与其他状态组合时，若缺少 `RUNNING`（例如 `[PAUSED, UNHEALTHY]`），
服务端返回 `InvalidParameter`。

滚动发布或回滚期间，请使用等价的生命周期筛选，例如 `[RUNNING]` 或
`[RUNNING, PAUSED]`。对上面的第一条查询续页时，从 JSON 输出的
`.Data.Pagination.NextCursor` 读取分页游标并传给 `--next-token`，
同时保留原有的筛选条件、`--max-results` 和 `--need-total-count`。

```bash
agr instance list --filters '[{"Name":"Status","Values":["RUNNING","UNHEALTHY"]}]' --max-results 50 --need-total-count --next-token '<token>' -o json
```

切换筛选条件时，清空 `NextToken`，从首页重新查询。

## 筛选沙箱工具

```bash
agr tool list --filters '[{"Name":"ToolId","Values":["sdt-xxxx"]},{"Name":"ToolType","Values":["browser"]},{"Name":"SubAccountUin","Values":["3321337994"]}]'
```

服务端对多个筛选维度取交集，每个维度可传多个字符串。使用 `ToolId` 或
`SubAccountUin` 筛选时，`Values` 数组必须非空，且每一项都必须是非空白字符串。
只要有一项为空或仅包含空白字符，例如 `["3321337994", " "]`，服务端就会返回
`InvalidParameterValue`。顶层 `--tool-ids`（`--request` 中的 `ToolIds`）非空时，
服务端优先按顶层 ID 查询并忽略 `Filters`。

## 沙箱快照、恢复与实例克隆

Runtime Snapshot API 当前为 Beta，后续可能发生不兼容变更或被弃用。
从已启用磁盘快照能力、处于运行状态的实例创建磁盘快照，保存返回的
`Snapshot.SnapshotId`，再用该 ID 查询、恢复或删除：

```bash
agr instance snapshot create --instance-id ins-source --memory=false --snapshot-name checkpoint --client-token snapshot-001 -o text
agr instance snapshot list --snapshot-ids snapshot-xxxx -o text
agr instance create --snapshot-id snapshot-xxxx --client-token restore-001 -o text
agr instance snapshot delete snapshot-xxxx -o text
```

请显式传入 `--memory=false`。省略时 CLI 不发送 `Memory`；服务端默认包含内存，
除非源实例已配置为仅磁盘快照。当前暂不支持内存快照。
重试创建时保持相同的 `ClientToken` 和请求参数。

快照状态为 `ACTIVE` 后才能恢复。恢复会使用快照保存的工具配置创建新实例，
因此不能再传入 `--tool-id` 或 `--tool-name/-t`，不会恢复运行中的进程和内存状态。
`--snapshot-id` 与 `--source-instance-id`、`--tool-id`、`--tool-name/-t` 互斥，
`--request` 中的 `SnapshotId` 也不能与 `SourceInstanceId`、`ToolId`、`ToolName` 同时指定。

标准输入为 TTY 时，删除前会提示确认，默认取消。使用 `--yes`（`-y`）跳过确认；
`--non-interactive` 或非 TTY 标准输入也会直接执行，不提示确认。
删除成功表示请求已受理，清理可能异步完成。

列表返回 `NextToken` 供后续翻页。先使用 `--max-results 20`，再传入返回的
`--next-token`，并保持过滤条件、快照 ID（包括数组顺序）和 `Limit` 不变。
`MaxResults` 可以在翻页时调整；`NextToken` 为空表示没有后续页。
也支持 `--offset`/`--limit` 分页，以及 `--limit` 与 `--next-token` 组合。

`Offset` 必须非负；`Limit` 和 `MaxResults` 接受 0–100，两者均省略或为 0 时，
服务端使用默认页大小 20。正数 `MaxResults` 不能与正数 `Offset` 或 `Limit` 组合；
非空 `NextToken` 不能与正数 `Offset` 组合。

源实例必须已启用磁盘快照能力，未启用该能力的实例无法克隆。使用该源实例的 ID
克隆出独立的新实例：

```bash
agr instance create --source-instance-id ins-source --client-token clone-001 -o text
```

新实例继承源实例的工具，因此可以省略工具选择参数；若提供，则必须与源实例的工具匹配。
克隆会复制源实例的系统盘，之后两者的系统盘写入相互独立，不保留运行中的进程和内存状态。
向 `--source-instance-id` 传入实例 ID 进行克隆；向 `--snapshot-id` 传入
已保存的快照 ID 进行恢复。

## Debug Tool 创建

使用 `agr instance debug --tool-id` 或 `--tool-name` 基于现有工具创建一份
Debug Tool。新工具会保留源工具配置，把启动命令改为 `/envd`，并将
`ccr.ccs.tencentyun.com/ags-image/envd:0.5.14-oci@sha256:43c08fd82898943f93f551d9ccb0cd1792d45d5ae4e315f9146e69efe216f27d` 镜像内的
`/usr/bin/envd` 挂载到 `/envd`。源工具必须配置 `RoleArn`，因为
镜像类型的存储挂载依赖该角色。

```bash
debug_instance_id=$(agr instance debug --tool-id "$tool_id" \
  --timeout 30m \
  -o json --jq '.Data.InstanceId')
```

## Deployment

Deployment 为 Sandbox Tool 提供稳定的远端访问入口，并管理入口背后的
Sandbox Instance。伸缩配置决定活跃容量，生命周期配置决定实例空闲后的处理方式。

以下示例假设 `tool_id` 已保存一个现有 Sandbox Tool 的 ID。

### 创建和查看 Deployment

Deployment 名称必须符合 DNS-1123 规范、保持唯一，且创建后不可修改。
复杂配置既可以直接传入 JSON，也可以用 `@file` 从文件读取，或用 `-` 从标准输入
读取。

```bash
deployment_id=$(agr deployment create \
  --deployment-name workspace-service \
  --tool-id "$tool_id" \
  --scaling-configuration '{"MinInstanceCount":0,"MaxInstanceCount":10,"MaxInstanceRequestConcurrency":100}' \
  --lifecycle-configuration '{"IdleTimeoutSeconds":300,"IdleAction":"PAUSE"}' \
  -o json --jq '.Data.Deployment.DeploymentId')

agr deployment get "$deployment_id"
agr deployment list
```

默认情况下，`create`、`get`、`update` 输出便于阅读的详情，`list` 紧凑展示
伸缩、生命周期、亲和性和资源存续时间。脚本需要完整 API 响应时使用 `-o json`。

### 更新配置

更新伸缩或生命周期配置时，传入的对象会完整替换原配置，而不是局部修改。因此，
被更新的配置对象必须包含它的全部字段。

```bash
agr deployment update "$deployment_id" \
  --scaling-configuration '{"MinInstanceCount":1,"MaxInstanceCount":20,"MaxInstanceRequestConcurrency":100}' \
  --lifecycle-configuration '{"IdleTimeoutSeconds":600,"IdleAction":"STOP"}'
```

创建 Deployment 时可以省略配置对象中的部分字段，服务端会补齐默认值。可通过
`agr deployment create --help` 和 `agr deployment update --help` 查看字段说明。

### 删除 Deployment

删除命令默认在服务端接受请求后返回。添加 `--wait` 后，会复用 Tool 和 Instance
命令的等待机制持续轮询；远端 Deployment 消失时视为成功，异步删除进入
`DELETE_FAILED` 时会报告服务端返回的 `StatusReason`。

```bash
agr deployment delete "$deployment_id"
agr deployment delete "$deployment_id" --wait
```

### 将 Deployment 端口代理到本机

`deployment proxy` 只推荐用于本地调试。只写一个端口时，本地和远端使用相同
端口；`本地端口:远端端口` 可映射不同端口。

```bash
# http://127.0.0.1:8080 转发到远端 8080 端口
agr deployment proxy "$deployment_id" 8080

# http://127.0.0.1:3000 转发到远端 8080 端口
agr deployment proxy "$deployment_id" 3000:8080
```

代理支持 HTTP、SSE 和 WebSocket，不支持原始 TCP。默认只监听
`127.0.0.1`；通过 `--address` 监听非回环地址会把调试代理暴露到网络，并输出
风险提示。

## 托管 Harness（preview）

预览模式提供 `agr model-provider` 和 `agr harness`，支持创建 Agent、
通过 ACP 对话、发布修订与回滚。[完整使用流程](HARNESS-zh.md) 包含前置资源、
会话恢复、真实 MCP 接入与清理。发布影响新实例，已有实例保留原快照。

## 控制面端点与数据面域名

| Flag | 默认值 | 作用对象 |
|---|---|---|
| `--cloud-endpoint` | `ags.tencentcloudapi.com` | 控制面 API 端点 |
| `--domain` | `tencentags.com` | 数据面域名（browser、exec 等数据通道）|

`--cloud-endpoint` 同时作用于常规资源命令与 `agr api call`；`--domain`
仅影响数据面访问。两者也可通过 `~/.agr/config.toml` 中的
`cloud_endpoint` / `domain` 字段，或 `AGR_CLOUD_ENDPOINT` /
`AGR_DOMAIN` 环境变量设置。两个开关相互独立。

## 会话空间、会话与历史

通过 `agr session` 完成整个会话流程：`agr session space` 管理业务空间，
`session create/get/list/update/delete` 管理具体会话，`agr session event`
追加和查询交互历史。

先选择已有空间，或按业务用途创建空间。保存服务端返回的 `SpaceId`，不要
根据空间名称构造 ID。空间查询使用当前选择的账号和地域，后续会话使用
已返回的空间 ID。

```bash
agr session space list -o text
agr session space create --name customer-support --description 'Customer support sessions' -o text
```

将下面的示例空间 ID 替换为返回的 ID。`UserId` 来自调用方业务系统，不是
腾讯云账号 ID。每轮操作使用相同的 SpaceId、UserId 和 SessionId。创建时
SessionId 可选，请保存返回的 ID 用于后续操作。公开契约没有规定使用相同
ID 重试创建的结果。

```bash
space_id=space-a1b2c3d4
user_id=user-123
session_id=session-123

agr session create --space-id "$space_id" --user-id "$user_id" --session-id "$session_id" --title 'Support request' -o text
agr session event append --space-id "$space_id" --user-id "$user_id" --session-id "$session_id" --event '{"EventId":"event-123","Author":"user","Content":{"Role":"user","Parts":[{"Text":"Hello"}]}}' -o text
agr session get --space-id "$space_id" --user-id "$user_id" --session-id "$session_id" -o text
agr session event list --space-id "$space_id" --user-id "$user_id" --session-id "$session_id" --offset 0 --limit 50 -o text
```

EventId 可选，为空时由服务端生成；公开契约不承诺重复 EventId 会去重。
`--event` 也支持 `@event.json` 和
`-`/stdin。会话快照不代表完整历史；通过 `event list` 增加 `--offset`
读取后续页，直到获取全部事件。使用
`session list --space-id ... --user-ids ...` 查找某个业务用户的会话，通过
`session update` 修改标题或元数据。

当前 `session get` 响应没有事件列表字段，即使传入 `--num-recent-events`
也不能从该响应获取事件；查询事件请使用 `session event list`。

删除空间前，先删除其中的会话：

```bash
agr session delete --space-id "$space_id" --user-id "$user_id" --session-id "$session_id" -o text
agr session space delete --space-id "$space_id" -o text
```

空间删除是单独的操作。服务端只允许删除没有会话、事件或用户状态的
非默认空间；空间是否可以删除，应以服务端返回结果为准。

此前 preview 的 `agr session-space` 已统一为 `agr session space`，旧命令及
schema ID 不保留兼容别名。通过 `agr session --help`、
`agr session space --help` 和 `agr session event --help` 分层发现命令。
自动化使用 `-o json`，接口结构可通过
`agr schema session.space.create -o json` 查看。

## 运维事件

通过 `agr event list` 查询当前配置的账号和地域中的运维事件。这些事件
描述云资源；会话交互历史仍通过 `agr session event list` 查询。

```bash
agr event list -o text
agr event list --mode Aggregate --limit 20 -o json
agr event list --filters '[{"Name":"ObjectId","Values":["<resource-id>"]}]' -o text
agr event list --filters @filters.json -o json
cat filters.json | agr event list --filters - -o json
```

将 `<resource-id>` 替换为事件返回的资源 `ObjectId`。支持区分大小写的过滤名：
`Source`、`ObjectType`、`ObjectId`、`EventType`、`EventLevel`、`Reason`、
`EventId`、`ToolId`、`ToolType` 和 `Message`。最多 12 个条件，名称不能重复；
每项包含 1–20 个非空值，每值不超过 256 字节。重复 `--filters` 时最后一个
值生效。完整 `--request` 同样支持 inline JSON、`@file` 和 stdin，不能与字段
flag 混用。

七个查询成员都可省略，由服务端补默认值：`Raw`、`Desc`、offset 0、limit 10、
EndTime=当前时间、StartTime=EndTime 前一小时。时间使用 RFC3339，查询范围
包含起点、不包含终点，限制在最近七天内。保留期和未来时间校验以服务端时钟为准。

分页时固定相同的时间窗口、filters、mode、order 和页大小。例如响应返回有效
窗口时，先保存两端再读取下一页：

```bash
page=$(agr event list --mode Raw --order Asc --limit 20 -o json)
START=$(printf '%s\n' "$page" | jq -er '.Data.StartTime')
END=$(printf '%s\n' "$page" | jq -er '.Data.EndTime')
agr event list --mode Raw --order Asc --start-time "$START" --end-time "$END" --offset 20 --limit 20 -o json
```

若响应缺少任一有效时间，请自行选择保留期内的 RFC3339 两端，并从 offset 0
重新查询。Offset 范围为 0–10000，limit 为 1–100；命令每次只取一页。
`Raw` 按去重后的事件分页，使用 `OccurredAt` 排序；`Aggregate` 按聚合结果
分页，使用 `LastOccurredAt` 排序。生命周期事件在聚合模式下仍逐条展示，Count=1。

文本展示资源、类型、级别、原因及对应时间/次数。JSON 保留 `Events`、
`TotalCount`、`RequestId`、可选的有效窗口/mode、全部事件字段和未知字段。
模式相关字段可缺省；时间保留时区偏移，整数保留精度。`Extensions` 是 JSON
编码的字符串，不是对象。此只读列表支持 text 和 JSON；NDJSON 仍限流式命令。
通过 `agr event --help`、`agr event list --help` 或
`agr schema event.list -o json` 查看接口。

## 上传 Registry Plugin

准备已有 Registry 和本地 Plugin 文件。创建记录时使用
`--descriptor-type PLUGIN`，`FILE` 来源声明原始文件字节数（1 字节至 52 MiB）。
也可以提供 64 位小写十六进制 `SHA256` 摘要。

```bash
plugin=./plugin.bin
registry_id=reg-xxxx
source=$(jq -cn --argjson bytes "$(wc -c < "$plugin")" '{Type:"FILE",SizeBytes:$bytes}')
result=$(agr registry record create --registry-id "$registry_id" --name my-plugin \
  --descriptor-type PLUGIN --file-source "$source" -o json)
record_id=$(printf '%s\n' "$result" | jq -er '.Data.RecordId')
version_id=$(printf '%s\n' "$result" | jq -er '.Data.Version.VersionId')
upload_url=$(printf '%s\n' "$result" | jq -er '.Data.UploadURL')
curl --fail --proto '=https' --upload-file "$plugin" \
  --header 'Content-Type: application/octet-stream' "$upload_url"
agr registry record get --registry-id "$registry_id" --record-id "$record_id" \
  --version-id "$version_id" -o json
```

在 `Data.ExpireTime` 前上传。`Data.Version.ContentStatus` 为 `READY` 时，
文件内容已就绪。如果仍在准备，继续查询同一版本。审批和设置 stable 标签
是独立操作。

上传新版本时，向 `registry record update` 传 `Type=FILE` 的 `--file-source`，
使用新返回的上传链接和 Version ID。复用同一 Record 内已就绪的 Skill 或
Plugin 文件时，更新命令使用
`--file-source '{"Type":"VERSION","SourceVersionId":"rv-xxxx"}'`，无需上传。
`--metadata` 接收 `Name` / `Value` 对象数组，`--supported-harness-versions`
接收 `HarnessEngine` / `HarnessEngineVersion` 精确配对的对象数组。两项都
作用于新版本，省略时为空，包括复用旧文件的场景。完整请求可用
`--request @file` 从 JSON 文件传入。

## 原始 API 调用

每个已映射 API 操作的稳定入口仍是对应的资源命令。当需要调试或访问
资源命令尚未覆盖的字段时，可以使用 `agr api call`：

```bash
agr api call DescribeSandboxInstanceList --request '{"Limit":1}'
agr api call StartSandboxInstance --request @start.json
agr api call StopSandboxInstance --request - < stop.json
```

## MCP 服务器

`agr mcp serve` 启动 **stable** 模式的本地 stdio MCP 服务器，在进程内复用本机已配置
的 AGR 凭据与地域快照。仅列出工具不需要凭据；调用云端操作需先配置有效凭据（运行
`agr init` 或设置 `TENCENTCLOUD_SECRET_ID`、`TENCENTCLOUD_SECRET_KEY` 与
`AGR_REGION`，可通过 `agr status` 核对）。

**stdout** 专用于 MCP JSON-RPC 帧，启动错误写到 **stderr**。配置里默认
`output = "json"` 不会阻止启动；显式传 `-o json`、`-o ndjson`、`--jq`、
`--generate-skeleton` 会被拒绝。`--debug` 与 `--debug-log` 会被忽略。

> **本地 stdio MCP 与托管 Code MCP 的区别：** `agr mcp serve` 在本机通过 stdio 运行，
> 复用腾讯云 CAM AK/SK 管理工具与沙箱；如果仅需免本地安装、使用 AGS API Key 接入
> 远端托管 HTTPS 代码执行端点，请参阅
> [skills/tencent-ags/references/access-and-sdk.md](skills/tencent-ags/references/access-and-sdk.md)。

### 在常见 MCP 客户端中配置

**Claude Code**

```bash
# 默认模式（10 个核心工具 + agr_search）
claude mcp add agr -- agr mcp serve

# 只读模式
claude mcp add agr -- agr mcp serve --read-only

# 授权本机工作目录用于文件上传/下载
claude mcp add agr -- agr mcp serve --allow-dir /path/to/workspace
```

**Codex CLI**

```bash
# 默认模式
codex mcp add agr -- agr mcp serve

# 只读模式并显式指定地域
codex mcp add --env AGR_REGION=ap-guangzhou agr -- agr mcp serve --read-only
```

如果已通过 `agr init` 初始化 `~/.agr/config.toml`，Codex 会自动复用该本地配置
文件。如果仅在终端通过环境变量提供凭据而没有本地配置文件，请在
`~/.codex/config.toml` 的 `[mcp_servers.agr]` 下按变量名转发，无需把密钥值写入
宿主配置：

```toml
env_vars = ["TENCENTCLOUD_SECRET_ID", "TENCENTCLOUD_SECRET_KEY", "AGR_REGION"]
```

使用临时 STS 凭据时，还需在 `env_vars` 中一并加入 `"TENCENTCLOUD_TOKEN"`。

**Claude Desktop / Cursor / 其它支持 `mcpServers` JSON 的宿主**

只读配置（移除 `--read-only` 即为默认模式）：

```json
{
  "mcpServers": {
    "agr": {
      "command": "agr",
      "args": ["mcp", "serve", "--read-only"]
    }
  }
}
```

标准沙箱并授权本机工作目录：

```json
{
  "mcpServers": {
    "agr": {
      "command": "agr",
      "args": ["mcp", "serve", "--allow-dir", "/path/to/workspace"]
    }
  }
}
```

通过可重复的 `--include` 与规范 command ID 精简或指定长尾工具集（可选通过 `env`
指定地域或启用预览功能）：

```json
{
  "mcpServers": {
    "agr": {
      "command": "agr",
      "args": [
        "mcp",
        "serve",
        "--include",
        "instance.list",
        "--include",
        "deployment.list"
      ],
      "env": {
        "AGR_REGION": "ap-guangzhou"
      }
    }
  }
}
```

### 典型 Agent 工作流

1. **查看工具并启动沙箱**：先调用 `agr_tool_list` 查找可用工具，再调用
   `agr_instance_create`（可传 `wait: true` 等待实例就绪）。
2. **执行命令、代码与文件传输**：使用返回的实例 ID 调用 `agr_instance_exec`、
   `agr_instance_code_run`、`agr_instance_file_upload` 与
   `agr_instance_file_download`。
3. **清理资源**：完成后调用 `agr_instance_delete` 并传入 `confirm: true`（支持
   `dry_run` 的删除工具可先传 `dry_run: true` 预览）。
4. **发现并启用长尾命令**：默认模式下可先调用 `agr_search` 搜索当前通道可选的规范
   command ID（例如 `deployment.list`、`pre-cache-image-task.list`），再通过可重复
   的 `--include` 固化到宿主配置中。

### 默认工具与访问控制

默认暴露 **10** 个核心业务工具，外加 **`agr_search`**（在当前 channel 中搜索可启用的命令，用于挑选 `--include`）：

| 类型 | MCP 工具名 | Command ID |
|------|------------|------------|
| 只读 | `agr_instance_list`、`agr_instance_get`、`agr_tool_list`、`agr_tool_get` | `instance.list`、`instance.get`、`tool.list`、`tool.get` |
| 沙箱写 / 执行 / 文件 | `agr_instance_create`、`agr_instance_delete`、`agr_instance_exec`、`agr_instance_code_run`、`agr_instance_file_upload`、`agr_instance_file_download` | 对应 `instance.*` ID |

- **`--read-only`** 仅保留已审计的只读工具，优先于 **`--include`**。未指定 **`--include`** 时保留 **`agr_search`**。
- **`--include <command-id>`**（可重复）会用所列允许命令（含已审计的长尾命令）**完整替换**对外提供的工具集，不再提供 **`agr_search`**。未知、拒绝（例如 `api.call`、`credential.secret.*`、`apikey.create`、`instance.browser.vnc`、预签名 URL、本机 daemon 或交互式命令）或与 **`--read-only`** 冲突的 ID 会在启动时立即失败。
- 设置 **`AGR_UNSTABLE_PREVIEW=1`**（例如在宿主 JSON 中配置 `"env": {"AGR_UNSTABLE_PREVIEW": "1"}`）时，预览字段与命令受相同策略约束；预览命令仍遵循预览稳定性语义。

### 安全边界

要求 MCP Host 对破坏性工具逐项审批。删除类工具另需 **`confirm: true`**，除非命令支持 **`dry_run`** 且传入 **`dry_run: true`**。

**`agr_instance_exec`** 与 **`agr_instance_code_run`** 要求已有实例（不支持临时实例、**`--file`** 或 stdin 回退）。远端执行超时 **2 分钟**，响应上限 **4 MiB**。

默认禁用本机路径传输，内联传输上限 **2 MiB**。可重复 **`--allow-dir <dir>`** 授权可信目录，并在其下提供绝对路径 **`local_path`**（本地上传上限 **32 MiB**，下载上限 **64 MiB**）。默认拒绝覆盖已有文件，除非 **`overwrite: true`**。

客户端在工具调用中提供 **`_meta.progressToken`** 时，服务端会发送进度通知（建议使用字符串 token）。大输出调用请作为独立请求发送，不要放进旧式 JSON-RPC batch。

## Agent Skill

本仓库在 [`skills/tencent-ags/`](skills/tencent-ags/) 内置了原生 **`tencent-ags`**
Agent Skill，用于在 AI 编码助手（如 Claude Code、Cursor、Codex 等）中提供腾讯云
AGS 官方文档检索路由、CLI/SDK 契约规范与运维护栏。

### 安装与更新

通过 `skills` CLI 直接从 GitHub 安装：

```bash
# 全局安装到受支持的 AI 编码助手
npx skills add TencentCloudAgentRuntime/ags-cli --skill tencent-ags -g

# 或仅安装到当前项目
npx skills add TencentCloudAgentRuntime/ags-cli --skill tencent-ags -p
```

更新已安装的 Skill：

```bash
# 全局范围
npx skills update tencent-ags -g

# 项目范围
npx skills update tencent-ags -p
```

也可以 clone 本仓库后，直接将 `skills/tencent-ags/` 目录复制到对应 AI 客户端的本地
skills 目录。

### 包含内容

| 文件 | 适用范围 |
|------|----------|
| [`skills/tencent-ags/SKILL.md`](skills/tencent-ags/SKILL.md) | Skill 入口说明、触发范围、前置更新检查与索引路由 |
| [`skills/tencent-ags/references/INDEX.md`](skills/tencent-ags/references/INDEX.md) | 官方文档检索入口（`llms.txt`）、三层凭据隔离规范、CLI 契约核对与操作安全护栏 |
| [`skills/tencent-ags/references/access-and-sdk.md`](skills/tencent-ags/references/access-and-sdk.md) | 交互登录/执行/端口转发、直连 HTTP/WSS 端口 URL 与 Sandbox Token、E2B SDK v2.0+、AGS API Key 生命周期、托管 Code MCP 与本地 `agr mcp serve` |
| [`skills/tencent-ags/references/custom-image.md`](skills/tencent-ags/references/custom-image.md) | 自定义容器镜像（`linux/amd64`、内置 `envd`、仓库鉴权、`RoleArn`、探针、预热与 `agr instance debug`） |
| [`skills/tencent-ags/references/network-storage-iam.md`](skills/tencent-ags/references/network-storage-iam.md) | VPC 单子网网络、CAM 角色与 `RoleArn`、COS/CFS/Image 存储挂载、CLS 日志与删除边界 |
| [`skills/tencent-ags/references/triage.md`](skills/tencent-ags/references/triage.md) | 证据优先的故障排查、镜像架构/预热报错、配额上限与重试原则 |

### 与 `agr mcp serve` 配合使用

建议将 **`tencent-ags`** Skill 与 **`agr mcp serve`**（或直接调用 `agr` CLI）配合
使用：Skill 负责提供官方文档路由、架构决策、凭据隔离与安全护栏，`agr mcp serve`
负责通过 MCP 安全执行沙箱与工具操作。

## 命令一览

```text
agr                              打印帮助
agr init                         初始化本机 CLI 配置与凭据
agr version                      版本信息
agr status                       当前配置状态
agr schema [command]             机器可读命令 schema
agr doctor                       诊断配置与连通性
agr explain <CODE>               解释错误码与修复建议

agr instance create              创建实例
agr instance list                列出实例
agr instance lookup <id> [id...] 按 ID 点查实例健康或生命周期状态
agr instance snapshot create     创建沙箱快照（Beta）
agr instance snapshot list       查询沙箱快照（Beta）
agr instance snapshot delete     请求删除沙箱快照（Beta）
agr instance get <id>            实例详情
agr instance update <id>         更新 timeout / metadata
agr instance pause <id>          暂停实例
agr instance resume <id>         恢复实例
agr instance delete <id>         删除实例
agr instance debug --tool-id <id>  基于工具创建 Debug 实例

agr instance code run <id>       在实例中执行代码
agr instance exec <id> -- CMD    在实例中执行 shell 命令
agr instance file upload <id>    上传文件
agr instance file download <id>  下载文件
agr instance login <id>          PTY 终端会话
agr instance browser vnc <id>    显示 VNC URL
agr instance proxy <id> PORT     端口转发到 localhost
agr instance mobile ...          Mobile ADB 操作

agr deployment create            创建 Deployment
agr deployment list              列出 Deployment
agr deployment get <id>          查看 Deployment 详情
agr deployment update <id>       更新 Deployment 可变配置
agr deployment delete <id>       删除 Deployment
agr deployment proxy <id> PORT   本地调试七层代理

agr registry ...                 管理 Registry、记录和 Skill 包
agr session ...                  管理会话空间、会话与事件
agr session space ...            管理会话空间
agr session event ...            追加和查询会话事件

agr tool list/create/fork/get/update/delete
agr apikey create/list/delete
agr pre-cache-image-task create|list|get
agr event list
agr mcp                             将 MCP Host 接入 AGR
agr mcp serve                       通过 MCP stdio 提供 AGR 工具
agr completion bash|zsh|fish|powershell
```

仅预览可用的命令（`agr harness`、`agr model-provider`、`agr volume`、
`agr volume-template`）在默认 `stable` 模式下不会出现在帮助中；使用
`AGR_UNSTABLE_PREVIEW=1 agr --help` 可列出，详见
[启用预览命令和字段](#启用预览命令和字段)。

### 镜像和镜像卷预热

`agr pre-cache-image-task` 默认操作普通镜像（`image`）。创建、查询或列出镜像卷预热任务时，
请传入 `--pre-cache-type image_volume`。

两种资源都支持 `--idle-ttl`。创建时省略该参数，新资源继承账号清理策略，
复用已有资源则保留原 TTL，包括 `0`（永不自动清理）。显式传入 `--idle-ttl inherit` 可恢复继承。

若访问仓库需要凭证资源（`CredentialId`）或私有网络（`NetworkConfig`），可通过
`--image-registry-config` 传入内联 JSON、`@file` 或 `-`（标准输入）。
通过 VPC 访问时，`NetworkConfig` 中的 `VpcId`、`SubnetId` 和 `SecurityGroupId` 必须同时填写。
下方的 `custom` 私有仓库示例省略了 `--pre-cache-type`，默认预热普通镜像。

```bash
agr pre-cache-image-task create --image "$image" --image-registry-type "$registry_type" --pre-cache-type image_volume --idle-ttl 30m -o json
agr pre-cache-image-task create --image registry.example.com/app:v1 --image-registry-type custom \
  --image-registry-config '{"CredentialId":"agc-example","NetworkConfig":{"VpcId":"vpc-example","SubnetId":"subnet-example","SecurityGroupId":"sg-example"}}' -o json
```

查询时可使用创建返回的 `PreCacheImageId`（普通镜像以 `pcimg-` 开头，镜像卷以 `pcvol-` 开头），
也可同时提供 `ImageDigest`、`Image` 和 `ImageRegistryType`。两种查询方式互斥。
按镜像参数查到尚未登记的结果时，响应可能省略 `PreCacheImageId`。

```bash
agr pre-cache-image-task get --pre-cache-type image_volume --pre-cache-image-id pcvol-example -o json
agr pre-cache-image-task get "$image_digest" --image "$image" --image-registry-type "$registry_type" --pre-cache-type image_volume -o json
```

每次只能列出一种资源。以下两种分页方式互斥，翻页时请保持筛选条件不变。

- 传入 `--offset`（包括 `0`）或 `--limit`（1–100，默认 20）即启用普通分页。
  镜像卷的 `Offset` 上限为 20000。此时 `NextToken` 为空字符串，默认返回
  `TotalCount`，可用 `--need-total-count=false` 关闭。
- 游标分页使用 `--max-results` 和 `--next-token`，默认不返回总数。
  翻页时请保持每页数量和 `--need-total-count` 不变。

`image` 按字面左前缀匹配，不区分大小写，最多传入 5 个值。结果按镜像地址和 ID 升序排列。
旧游标失效时请从第一页重新查询。仅普通镜像支持 `pre-cache-image-repository-id` 筛选条件。

```bash
agr pre-cache-image-task list --pre-cache-type image_volume --offset 0 --limit 20 -o json
agr pre-cache-image-task list --filters '[{"Name":"image","Values":["registry.example.com/team/"]}]' --max-results 20 -o json
```

卸载镜像卷时，通过 `DeletePreCacheImage` 按 ID 或完整镜像参数定位。
工具、实例或模板仍在引用的镜像卷无法卸载。卸载仅移除预热记录，底层镜像卷会保留。

```bash
agr api call DeletePreCacheImage --request '{"PreCacheType":"image_volume","PreCacheImageId":"pcvol-example"}' -o json
agr api call DeletePreCacheImage --request '{"PreCacheType":"image_volume","Image":"example:latest","ImageDigest":"sha256:<digest>","ImageRegistryType":"personal"}' -o json
```

可用以下命令查询账号镜像预热并发上限。

```bash
agr api call DescribeQuotaOverview --request '{}' -o json \
  --jq '.Data.Response.Response.AccountQuotaOverview.Quota.PreCacheImageConcurrency'
```

该配额字段可能不返回。

## 机器可读输出

支持 `-o json` 的命令在 stdout 返回一份 `agr.v1` envelope：

```json
{
  "SchemaVersion": "agr.v1",
  "Command": "instance.create",
  "Status": "succeeded",
  "Data": { "InstanceId": "sandbox-xxx", "ToolName": "my-tool" },
  "Failure": null,
  "Warnings": [],
  "Meta": { "DurationMs": 123 }
}
```

示例：

```bash
agr instance create --tool-id "$tool_id" -o json --jq '.Data.InstanceId'
agr instance list -o json --jq '.Data.Items[].InstanceId'
agr status -o json --jq '.Data.Region'
agr schema -o json --jq '.Data.ExitCodes'
```

`--jq` 必须与 `-o json` 一起使用。JSON envelope 使用 `agr.v1`，
NDJSON 事件使用 `agr.events.v1`。

## 流式输出

只有 `instance code run` 与 `instance exec` 支持机器可读的流式输出：

```bash
agr instance code run "$id" -c "print(1)" --stream -o ndjson
agr instance exec "$id" --stream -o ndjson -- tail -f app.log
```

每行 stdout 是一个 `agr.events.v1` JSON 事件。

## 退出码

| Exit | Kind | 说明 |
|---:|---|---|
| 0 | success | 成功 |
| 1 | error | 通用错误，细分原因查看 `Failure.Kind` |
| 2 | usage | 参数、flag 或输入错误 |
| 4 | auth | 凭证、鉴权或权限错误 |
| 255 | remote_execution_failed | 远端代码执行失败 |

`instance exec` 与 `instance mobile adb` 也可能透传下游进程的退出码（`0-255` 范围）。

完整列表见 `agr schema -o json --jq '.Data.ExitCodes'`。

## 全局 flag

```text
--config          配置文件路径（默认：~/.agr/config.toml）
-o, --output      输出格式：text、json、ndjson（`ndjson` 仅在显式传给受支持的流式命令时可用）
--jq              jq 表达式（仅 `-o json` 时生效）
--region          腾讯云 region（默认：ap-guangzhou）
--cloud-endpoint  控制面 API 端点（默认：ags.tencentcloudapi.com）
--domain          数据面域名（默认：tencentags.com）
--secret-id       腾讯云 SecretID
--secret-key      腾讯云 SecretKey
--non-interactive 禁用交互提示
--no-color        关闭 ANSI 颜色
--debug           将调试信息写到 stderr，并在本地保存完整脱敏日志
--debug-log       将调试日志追加到指定文件（自动开启 --debug）
```

环境变量：`TENCENTCLOUD_SECRET_ID`、`TENCENTCLOUD_SECRET_KEY`、
`AGR_OUTPUT`、`AGR_REGION`、`AGR_CLOUD_ENDPOINT`、`AGR_DOMAIN`、
`AGR_NON_INTERACTIVE`、`AGR_DEBUG`、`AGR_UNSTABLE_PREVIEW`、`NO_COLOR`。

`AGR_OUTPUT` 适合作为 `text` 或 `json` 的默认输出配置。若要获取流式事件，请在
`agr instance code run --stream` 或 `agr instance exec --stream` 上显式传
`-o ndjson`。

配置优先级：`--flag` > 环境变量 > `~/.agr/config.toml` > 默认值。使用 `agr status` 查看当前生效值及其来源。

## 故障排查

`--debug` 会将限长、脱敏后的错误链写到 stderr。JSON stdout 仍是单个 envelope，
NDJSON 流仍只输出一次终止事件；未知错误在普通模式下仍显示 `INTERNAL_ERROR`。
不生成堆栈转储或上传日志。

脱敏只替换凭据值本身，不删除周围文字，失败原因保持完整。替换范围：按精确值（原文及 URL
编码形式）替换当前生效的 SecretId/SecretKey/Token 以及 CLI 获取的 data-plane/deployment
访问 token；`Bearer`/`Basic` 后 16 个字符以上的凭据；URL 密码和签名 query 值。
不从文本中猜测其他请求头的值。

`--debug`（或 `AGR_DEBUG=1`）还会将完整脱敏诊断和 stderr 保存到
`~/.agr/logs/agr-<UTC 时间>-<随机后缀>.log`。可用 `--debug-log ./logs/agr.log`
开启 debug 并追加到指定文件。命令成功或失败时都会在 stderr
显示 `Debug log: <绝对路径>`。日志写入失败会给出警告，保留原命令结果和退出码。

复制的 stderr（包括远端程序输出）完整写入，不限制单行长度；只替换上述已知凭据值，
即使输出分段切开了凭据也能识别。远端程序自己的秘密 CLI 无从得知，不会脱敏，
与 `kubectl logs` 一致。远端程序原始 stderr 仍及时、原样显示在终端。

默认日志按进程新建，没有自动轮转或清理。后台 mobile tunnel 子进程跟随父进程最终生效的
debug 设置（显式 `--debug=false` 优先于继承的 `AGR_DEBUG=1`），开启时创建自己的默认日志文件，
不共用 `--debug-log` 指定的路径。若输出以可能是已知凭据开头的片段结束，
该片段写为 `[REDACTED]`。不再需要的旧日志需自行删除。

普通 text 错误和 JSON/NDJSON 的 Failure 字段（含嵌套 Details）也会脱敏；
普通错误字符串不截断，仅终端 debug 诊断限制为 8 KiB 加 UTF-8 安全截断标记。
URL 只替换密码和敏感 query 值；其他参数转义损坏时也不整段隐藏。
Details 中以凭据或请求头命名的字段（如 `Authorization`、`Cookie`、`SecretKey`）会被替换；
通用的 token/signature/sig 字段不仅凭名字隐藏。

mobile tunnel 获取 token 失败时保留云 API 分类和 RequestId；超时、取消保留各自分类。
握手 HTTP 401/403 返回 `TUNNEL_AUTH_FAILED`（退出码 4）。本地端口占用返回
`PORT_IN_USE`（退出码 2），可换端口或使用 `--port 0`；其他未分类 tunnel 操作
返回 `TUNNEL_ERROR` 并保留已观察到的原因。
其他 WebSocket 握手失败使用 `NETWORK_ERROR`（退出码 1），并按实际观察附带
`Failure.Details.Stage=websocket_handshake` 和 `HTTPStatus`，没有 HTTP 响应则省略状态码。
字段说明见 `agr schema -o json` 的 `Data.FailureDetails` 和 `agr explain NETWORK_ERROR`。
后台 `mobile connect` 保留子进程的结构化 Failure 和退出码，包括握手状态码和云 API RequestId。
没有有效子进程 Failure 时，按实际观察到的阶段返回 `TUNNEL_START_FAILED`、
`TUNNEL_EXITED`、`TUNNEL_PROTOCOL_ERROR` 或 `TUNNEL_READY_TIMEOUT`。
取消和 context deadline 保留各自分类；启动失败后会终止并回收子进程，清理等待有时间上限。

仅在成功创建日志文件时，失败结果才包含 `Failure.Details.LogPath`，文本输出也会显示该路径。
`--debug` 会转发给子进程，并在父进程 stderr 中单独显示 `tunnel log tail:`：
从文件末尾 64 KiB 中取最多 40 行，再限制为末尾 8 KiB 加截断标记。
摘录每行以 `  | ` 开头，并以 `end of tunnel log tail` 结束，避免把子进程自身的错误输出误认为父进程错误。
tunnel 日志记录在落盘前就会脱敏和限长，尾部日志显示前会再次脱敏。
日志文件创建失败不改变原始错误分类，也不会返回不存在的日志路径。

mobile WebSocket 握手诊断包含 `Endpoint`（不含用户信息、query 和 fragment）及
`TimeoutMs`（实际生效的握手预算，不是已耗时）。探测预算为 10 秒，运行期连接为
15 秒；更短的 context deadline 会缩短预算。DNS、连接和 TLS 失败仍统一记录为
`websocket_handshake`，不推测内部网络阶段；没有收到响应则省略 HTTP 状态。
请求 ID 仅依次读取 `X-TC-RequestId`、`X-Request-Id`，限制为不含空格的可打印 ASCII、
最多 256 字节，不保留其他响应头和响应正文。启动探测、恢复探测和运行期连接失败
均记录这些观察结果；启动失败还会跨后台就绪协议保留它们。token 获取失败保持独立分类。

其他边界按需补充 `Stage`、`Operation`，以及 `Program`、`Path`、`Field` 或
`InstanceId`。普通文本错误显示可用的边界信息；JSON/NDJSON 放在 `Failure.Details`。
文件错误保留底层 OS cause；配置解析或类型转换失败显示路径、可用的行列位置，
以及不含配置值的原因（如 TOML 语法错误，或字段名及其期望类型）。
不引用尚未成功加载的配置值，出错位置的输入字符显示为 `[REDACTED]`。连接准备失败使用 `remote_connect`；SDK 执行调用失败
使用 `remote_execute`，不据此推断远端程序是否已启动。PTY 在收到启动事件前使用
`remote_start`，之后使用 `remote_stream`。
云 SDK 保留 Code/Message/RequestId，并补目标、操作及已知调用预算；SDK 未提供的
HTTP 状态和响应头不填猜测值。没有收到 API 响应时，`ClientError.NetworkError`
归类为 `Kind=network`，但仍为 `Retryable=false`：SDK 无法说明请求是否已到达服务端，
重试前请先确认操作结果。代理 HTTP/WS 失败在脱敏、限长的 stderr 日志中记录
实际状态和白名单请求 ID，转发响应及流式协议保持不变。

远端程序正常返回非零退出码时，保留已有输出和退出码语义。诊断增强不代表业务操作可安全重试。

```bash
agr status
agr doctor
agr explain AUTH_FAILED
agr schema instance.create -o json
```

## License

详见 [LICENSE](LICENSE-AGR%20CLI.txt)。
