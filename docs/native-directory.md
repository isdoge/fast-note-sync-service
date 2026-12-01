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

- `enabled`：全局总开关，默认关闭。管理 API 切换后会持久化到本文件并立即生效。
- `allowed-roots`：唯一允许承载映射的主机目录，默认为空。为空时不能创建任何映射；不会因为打开全局开关而放开任意路径。
- `reconcile-interval-minutes`：周期全量对账间隔，默认 10 分钟。
- `debounce-seconds`：监听事件合并时长，默认 2 秒。
- `max-deletions-per-cycle`、`max-deletion-percent`：删除保护阈值，默认 50 项、20%。

管理 API 只能修改全局开关；允许根与阈值属于部署级配置，需编辑 `config.yaml` 后重启。

## 生命周期

1. **登记映射**：`POST /api/admin/native-directories`。只登记，不扫描、不写目录。
2. **`scan`**：只读预检，返回将要执行的动作、冲突与截断标记，不改磁盘、不改数据库。
3. **`adopt`**：按预检结果建立基线（`initialized=true`）。只有这一步会建立基线；它本身不写目标目录，也不改服务端资源。
4. **`enable` / `resume` / `rescan`**：未接管的映射会被拒绝（`code=555`，提示先执行 `action=adopt`）。接管后才会启动监听、周期对账与写回。

`disable` 只停止自动对账与监听，保留目录中的文件与全部基线状态，重新 `enable` 不会重扫基线。
`pause` 由管理员或删除保护触发；删除保护触发时会写入 `lastError` 并停止该映射的运行时，恢复需管理员处理后再 `resume`。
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
- 删除保护在应用任何删除动作之前生效：超过 50 项或超过本地文件数的 20% 时暂停映射，不执行删除，并在映射状态与 `lastError` 中暴露原因。
- 内部簿记目录 `.fns-native-dir/` 保存临时文件与本地删除的保留副本（`trash/<mappingID>/<timestamp>/...`），扫描始终跳过。

## 管理 API

所有端点要求生效管理员（`requireEffectiveAdmin`），响应沿用 `{code,message,data}` 信封。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/admin/native-directories` | 全局开关、允许根、全部映射 |
| GET | `/api/admin/native-directories/vaults?uid=N` | 列出所选用户的笔记库（仅 WebGUI 管理员，独立于 `/api/vault`） |
| POST | `/api/admin/native-directories/settings` | `{"enabled":true/false}`，持久化全局开关 |
| POST | `/api/admin/native-directories` | 创建映射 |
| GET | `/api/admin/native-directories/:id` | 单条映射与实时计数 |
| PUT | `/api/admin/native-directories/:id` | 修改映射；已有基线时禁止更换目标 |
| DELETE | `/api/admin/native-directories/:id` | 删除登记与状态，保留普通文件 |
| POST | `/api/admin/native-directories/:id/actions` | `scan`/`adopt`/`enable`/`disable`/`rescan`/`pause`/`resume` |
| GET | `/api/admin/native-directories/:id/conflicts` | 冲突列表 |
| POST | `/api/admin/native-directories/:id/conflicts/:conflictId/actions` | `keep_server`/`keep_local`/`keep_both`/`skip` |

创建/修改字段：`name`、`uid`、`vaultId`、`mode`（`readonly`/`bidirectional`）、`root`+`relativePath` 或 `path`、`includeNotes`、`includeAttachments`、`includeFolders`、`includeSettings`、`excludePatterns`、`enabled`。`includeNotes`/`includeAttachments`/`includeFolders` 缺省为 true，`includeSettings` 缺省为 false。

映射视图包含 `initialized`、`status`、`lastScanAt`、`lastSyncAt`、`pendingCount`、`failedCount`、`conflictCount`、`lastError`。

`actions` 的响应固定为 `{action, mapping, preview?}`：`preview` 仅在 `scan`/`adopt` 时返回。

## 内置 CLI

服务端二进制自带 `native-dir` 子命令，每条命令只发一次带 `Authorization: Bearer <token>` 的 HTTP 请求；不打开数据库、不启动第二守护进程、不依赖 WebGUI 专用端点。令牌只从 `--token` 或 `FNS_TOKEN` 读取，CLI 不打印、不落盘。

```bash
fns-server native-dir --server https://fns.example.com --token "$FNS_TOKEN" status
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

`--json` 输出原始响应。CLI 侧镜像复用 `/api/cli/native-directories` 认证路由。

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
