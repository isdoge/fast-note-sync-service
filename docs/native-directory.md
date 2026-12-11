# 内置本地目录

服务端内置的本地目录功能把 FNS 中已落盘的笔记、附件、文件夹与（可选的）配置物化到服务器主机上的普通目录；双向模式下，外部目录的改动会经完整业务写入口写回服务端。它不引入第二个守护进程，也不复用 Python 客户端。

## 配置

`config.yaml`：

```yaml
native-directory:
  enabled: false
  allowed-roots: []
  reconcile-interval-minutes: 10
  debounce-seconds: 2
  max-deletions-per-cycle: 50
  max-deletion-percent: 20
```

- `enabled`：全局总开关，默认关闭。管理 API 切换后会写入 `config.yaml` 并就地热生效（不中断现有服务连接）；后续通过配置文件监听也会幂等应用开关状态。
- `allowed-roots`：唯一允许承载映射的主机目录，默认为空。为空时不能创建任何映射；不会因为打开全局开关而放开任意路径。
- `reconcile-interval-minutes`：周期全量对账间隔，默认 10 分钟。
- `debounce-seconds`：监听事件合并时长，默认 2 秒。
- `max-deletions-per-cycle`、`max-deletion-percent`：删除保护阈值，默认 50 项、20%。

管理 API、CLI 与 WebGUI 均要求生效管理员权限（`requireEffectiveAdmin`，多用户部署建议显式配置 `user.admin-uid`）。管理 API 只能切换全局开关与管理映射；`allowed-roots` 与保护阈值属于部署级配置，需编辑 `config.yaml` 后重启生效。

## 生命周期

1. **登记映射**：`POST /api/admin/native-directories`。只登记，不扫描、不写目录。
2. **`scan`**：只读预检，返回将要执行的动作、冲突与截断标记（`truncated`），不改目标文件、不写标记、不改数据库。
3. **`adopt`**：按预检结果建立初始基线（`initialized=true`）并写入目录标记 `.fns-native-dir/marker.json`；两侧内容不同或缺少基线的项记为冲突，**不覆盖本地文件内容或修改时间**。
4. **`enable` / `resume` / `rescan`**：未初始化的映射会被拒绝（`code=555`，提示先执行 `action=adopt`）。初始化并 `enable` 后才会启动双向/只读对账、事件监听与周期同步。

`disable` 只停止自动对账与监听，保留目录中的文件与全部基线状态，重新 `enable` 不会重扫基线。
`pause` 由管理员、删除保护或挂载/标记保护触发；保护触发时会写入 `lastError` 并停止该映射的运行时，恢复需管理员处理后清理问题（如恢复 `.fns-native-dir/marker.json`）再执行 `resume`。
删除映射（`DELETE`）只删除登记、基线与任务记录，**不会删除目录中的普通文件**。

## 对账语义

- 判定依据是内容哈希，不是 mtime。笔记、附件、配置使用服务端同一套哈希实现；配置在哈希前会先解码 `fns-bin-v1:` 负载。
- 三方比较：服务端当前值、目录当前值、持久化基线。
  - 仅服务端变化：物化到目录。
  - 仅目录变化（双向）：经笔记/附件/配置的完整写入服务写回；只读模式忽略目录侧改动。
  - 两侧都变化或缺少基线：记为冲突，不自动选择。
  - 服务端删除且目录未改：删除本地文件（先移入内部回收目录），只读与双向一致。
  - 目录删除且服务端未改：双向模式把删除写回服务端（软删除/回收站）；只读模式只用服务端内容恢复本地副本。
- 重命名：当同一内容哈希恰好对应一条消失的服务端路径和一条新出现的目录文件时，折叠为一次原生重命名，保留历史与链接；存在多个候选时不做猜测，按删除+新增/冲突处理。
- 每次任务执行前都会重新读取当前状态；基线相等是唯一自动覆盖条件，mtime 不参与决策。

## 写入与安全

- 物化采用“目标文件系统内的临时文件 → fsync → chmod → rename”，随后 fsync 父目录；临时文件失败会被清理。目标是符号链接或目录时拒绝覆盖。
- 目录写回附件时，先复制到临时路径，再交给 `FileService.UpdateOrCreate` 完成仓库内的原子改名。
- 服务端广播通过既有 WebSocket 通道发出；服务自身写入的路径会在短时间内被监听器忽略，避免自触发循环。
- 监听器为 `radovskyb/watcher` 轮询实现（项目既有依赖），仅双向模式启用；另有启动恢复、周期对账与手动 `rescan` 作为兜底。
- 所有映射目标必须位于 `allowed-roots` 内；符号链接在创建与写入时都会解析并校验，嵌套或相同的映射目标直接拒绝。
- 删除保护在应用任何删除动作之前生效：单轮删除超过 `max-deletions-per-cycle` 或超过本地文件数的 `max-deletion-percent` 时暂停映射，不执行删除，并在映射状态与 `lastError` 中暴露原因。
- 挂载/标记保护（Mount Guard）：每轮同步前校验映射根目录可读且 `.fns-native-dir/marker.json` 存在并与当前 `mappingId` / `uid` / `vaultId` 一致；宿主机未挂载空目录或标记缺失时立即暂停并拒绝批量删除。
- 内部簿记目录 `.fns-native-dir/` 保存 `marker.json`、临时文件与本地删除的保留副本（`trash/<mappingID>/<timestamp>/...`），扫描始终跳过；同时自动跳过 `.git`、`.trash` 及旧版 `.fns_state.json`。

## 管理 API

所有端点要求生效管理员（`requireEffectiveAdmin`），Web 管理组额外要求浏览器登录会话（`x-client: WebGUI`），响应沿用 `{code,message,data}` 信封。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/admin/native-directories` | 全局开关、允许根、全部映射 |
| GET | `/api/admin/native-directories/migration-check` | 迁移检测：返回在线旧版 CLI（`fns-cli`）连接与 `allowed-roots` 下（3 层 / 500 目录）含 `.fns_state.json` 的候选目录 |
| GET | `/api/admin/native-directories/vaults?uid=N` | 列出所选用户的笔记库（仅 WebGUI 管理员，独立于 `/api/vault`） |
| POST | `/api/admin/native-directories/settings` | `{"enabled":true/false}`，持久化全局开关并热生效 |
| POST | `/api/admin/native-directories` | 创建映射 |
| GET | `/api/admin/native-directories/:id` | 单条映射与实时计数 |
| PUT | `/api/admin/native-directories/:id` | 修改映射；已有基线时禁止更换目标（`uid`/`vaultId`/目标路径） |
| DELETE | `/api/admin/native-directories/:id` | 删除登记与状态，保留普通文件 |
| POST | `/api/admin/native-directories/:id/actions` | `scan`/`adopt`/`enable`/`disable`/`rescan`/`pause`/`resume` |
| GET | `/api/admin/native-directories/:id/conflicts` | 冲突列表 |
| POST | `/api/admin/native-directories/:id/conflicts/:conflictId/actions` | `keep_server`/`keep_local`/`keep_both`/`skip`（只读模式禁选 `keep_local`） |

创建/修改字段：`name`、`uid`、`vaultId`、`mode`（`readonly`/`bidirectional`）、`root`+`relativePath` 或 `path`、`includeNotes`、`includeAttachments`、`includeFolders`、`includeSettings`、`excludePatterns`、`enabled`。`includeNotes`/`includeAttachments`/`includeFolders` 缺省为 true，`includeSettings` 缺省为 false。

映射视图包含 `initialized`、`status`、`lastScanAt`、`lastSyncAt`、`syncedCountsAvailable`、`syncedFileCount`、`syncedNoteCount`、`syncedAttachmentCount`、`syncedFolderCount`、`syncedSettingCount`、`pendingCount`、`failedCount`、`conflictCount`、`lastError`。

`syncedCountsAvailable` 仅在成功读取到已同步基线计数时为 `true`；为 `false` 时上述计数均为占位零值，客户端应隐藏计数而不是展示。计数数字代表已确认的同步基线（服务端与目录两侧一致并已建立基线），不代表正在待处理或存在冲突的条目。只读映射中的文件即使后续被本地工具修改，只要已有已确认的同步基线记录，仍会计入上述数量。

`actions` 的响应固定为 `{action, mapping, preview?}`：`preview` 在 `scan`/`adopt` 时返回；冲突处理后已解决（`resolved`）的冲突重复提交会被拒绝。

## 内置 CLI

服务端二进制自带 `native-dir` 子命令，每条命令通过一次带 `Authorization: Bearer <token>` 的 HTTP 请求与服务端通信；不直接打开数据库、不启动第二守护进程、不依赖 WebGUI 专用端点。令牌从 `--token` 或环境变量 `FNS_TOKEN` 读取，CLI 不打印、不落盘。

> **令牌要求**：`FNS_TOKEN` 必须使用在「令牌管理」或 `POST /api/token` 手动签发的 **API 令牌**。目录映射管理子命令（`status` / `scan` / `adopt` / `enable` / `disable` / `rescan` / `pause` / `resume` / `conflicts` / `resolve`）要求生效管理员的 API 令牌并包含 `config_r` / `config_w` 或 `*`；单篇读写命令（`note get|put`、`file get|put`）直接调用 `/api/note` 与 `/api/file`，使用携带对应 `note_r` / `note_w` / `file_r` / `file_w`（或 `*`）权限的手动 API 令牌即可。WebGUI 浏览器登录令牌（`IssueType=1`，绑定 `WebGUI` 客户端）在无头 CLI 请求中会被鉴权中间件按客户端限制（`code=314`）拒绝；非管理员令牌调用目录管理命令会被拒绝（`code=411`）。

```bash
fns-server native-dir --server https://fns.example.com --token "$FNS_TOKEN" status
fns-server native-dir --server ... scan --id 1
fns-server native-dir --server ... adopt --id 1
fns-server native-dir --server ... enable --id 1
fns-server native-dir --server ... disable --id 1
fns-server native-dir --server ... rescan --id 1
fns-server native-dir --server ... pause --id 1
fns-server native-dir --server ... resume --id 1
fns-server native-dir --server ... conflicts --id 1
fns-server native-dir --server ... resolve --id 1 --conflict 7 --action keep_server
fns-server native-dir --server ... note get --vault notes --path a.md [--out a.md]
fns-server native-dir --server ... note put --vault notes --path a.md --file ./a.md
fns-server native-dir --server ... file get --vault notes --path attachments/a.png --out ./a.png
fns-server native-dir --server ... file put --vault notes --path attachments/a.png --file ./a.png
```

`--json` 输出原始响应；`file get` 请求不存在的附件时直接失败，不会创建空的 `--out` 目标文件。CLI 管理命令复用普通鉴权路由组下的 `/api/cli/native-directories*`（需 `config_r` / `config_w` 权限及生效管理员身份）。

## 从旧版 FastNodeSync-CLI 迁移与处置引导

1. **先停旧客户端**：停止或暂停正在同步同一目录的旧版 Python `FastNodeSync-CLI` 进程/容器/定时任务，避免迁移期间并发写入。
2. **配置允许根并建只读映射**：在服务端 `config.yaml` 的 `native-directory.allowed-roots` 添加父目录，开启全局开关并在 WebGUI「系统设置 → 扩展 → 本地目录 / CLI」新建映射（可在页面「迁移与处置引导」中查看候选目录、粘贴旧版 `config.yaml` 本地解析预填，或用 API 创建；建议先选 `readonly`，原目录文件无需清空）。
3. **扫描预览与初始化目录**：先点「扫描预览」（`scan`）查看清单，确认后点「初始化目录」（`adopt`） 建立基线并生成 `.fns-native-dir/marker.json`；存在内容差异的文件会进入「冲突」由人工选择 `keep_server` / `keep_local` / `keep_both` / `skip`，不会按 `mtime` 盲目覆盖。
4. **切为正式运行并清理旧服务**：`enable` 后观察 1–2 个同步周期正常，再按需将映射改为 `bidirectional` 并改用 `fns native-dir note/file` 执行脚本读写（页面底部「命令行与本地智能体调用速查」可按当前地址与映射自动预填命令并一键复制给智能体）；随后卸载/禁用旧 `FastNodeSync-CLI` 的 systemd 服务、Docker 容器或 cron 任务并吊销旧专用令牌。旧目录遗留的 `.fns_state.json` 已由内置同步自动忽略，可按需手动删除。

## 实现位置

- 配置与模型：`internal/config/native_dir.go`、`internal/model/native_dir.go`
- 持久化：`internal/dao/native_dir_repository.go`（主库，四张表）
- 领域接口：`internal/domain/domain_native_dir.go`
- 扫描与计划：`internal/service/native_dir_scan.go`
- 对账、物化、写回、冲突：`internal/service/native_dir_sync.go`
- 任务队列与周期：`internal/service/native_dir_tasks.go`
- 文件监听：`internal/service/native_dir_watcher.go`
- 服务编排：`internal/service/native_dir_service.go`
- 管理 API：`internal/routers/api_router/handler_native_dir.go`（含跨用户 vault 列表）
- CLI：`cmd/native_dir.go`
