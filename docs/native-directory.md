# 内置本地目录与命令行（CLI）

用途：本文说明如何在 Fast Note Sync Service 中启用并管理内置本地目录同步，把服务端已同步的笔记、附件、文件夹和（可选）配置导出到服务器上的普通文件夹，供同机脚本、静态博客生成器或其他本地工具直接读写，无需再额外部署旧版 `FastNodeSync-CLI`；同时介绍内置命令行 `native-dir` 的目录管理与单篇读写用法。该功能默认关闭。

> [!TIP]
> - **给用户**：如果不想手动改 Docker 挂载、`config.yaml` 或做旧版 CLI 迁移，可以直接把这篇文档的链接或全文发给你的 AI 助手（如 Claude Code、Codex、Cursor 等），让它先检查你当前的部署环境，再按文内步骤代为配置。
> - **给 AI 助手**：动手前先只读检查用户的部署方式（Docker 还是二进制）、`docker-compose.yml` 挂载路径、现有 `config.yaml` 以及是否仍有旧版 `FastNodeSync-CLI` 在运行；修改配置、重启服务或停用旧服务前先备份并征得用户确认；绝不读取、打印或写入任何令牌/密钥到日志、聊天记录或 Git 提交；初始化映射前务必先做只读「扫描预览（`scan`）」，出现冲突必须交由用户决定，不要强行覆盖本地文件。

---

## 1. 功能定位与适用边界

Fast Note Sync（FNS）提供三种常见于本地脚本或 AI 接入的使用方式，按实际需求选择即可：

| 方式 | 适用场景 | 需要配置目录与 Docker 挂载？ | 需要 API 令牌？ |
| --- | --- | --- | --- |
| **内置本地目录同步** | 把整个库（或库内容）保持为服务器上的普通文件夹，供本地工具、博客构建器或同机智能体直接读写 | **是**（需配置 `allowed-roots`） | **否**（运行在服务端内部） |
| **内置 CLI 单篇读写** | 脚本、自动化任务或本机智能体按路径读写单篇笔记、上传/下载单个附件 | **否**（走 HTTP 接口 `/api/note`、`/api/file`） | **是**（需带对应读写权限的 API 令牌） |
| **MCP 服务** | 接入支持 MCP 协议的 AI 客户端（如 Cherry Studio、Cursor、ChatGPT 连接器） | **否** | **是**（或配置 [MCP OAuth](runbook/mcp-oauth-stytch.zh-CN.md)） |

---

## 2. 快速开始（配置与启用）

### 2.1 准备服务器目录

- **Docker 部署**：必须先把宿主机目录挂进容器，网页端和服务端只能访问容器内可见的目录。建议宿主机与容器内使用**同名路径**，避免路径混淆；不要直接挂载到 `/config` 或 `/storage` 数据目录内部。示例（在 `docker-compose.yaml` 的 `volumes:` 中增加一行）：

```yaml
services:
  fast-note-sync-service:
    image: ghcr.io/isdoge/fast-note-sync-service:latest
    container_name: fast-note-sync-service
    ports:
      - "9000:9000"
      - "9001:9001"
    volumes:
      - /data/fast-note-sync/storage/:/fast-note-sync/storage/
      - /data/fast-note-sync/config/:/fast-note-sync/config/
      - /opt/obsidian-vault:/opt/obsidian-vault
```

- **二进制直接部署**：无需容器挂载，确保运行 `fast-note-sync-service` 的系统用户对目标文件夹具备读写权限即可。

### 2.2 修改 `config.yaml`

在 `config.yaml` 中加入 `native-directory` 配置段（各字段详细说明也可对照 [配置项参考](runbook/configuration.zh-CN.md)）：

```yaml
native-directory:
  enabled: false                  # 全局总开关（可在网页端直接切换并即时生效）
  allowed-roots:                  # 允许承载映射的根目录白名单（Docker 下填容器内路径）
    - /opt/obsidian-vault
  reconcile-interval-minutes: 10  # 周期全量对账间隔（分钟）
  debounce-seconds: 2             # 文件变更防抖合并时长（秒）
  max-deletions-per-cycle: 50     # 批量删除保护：单轮最多允许删除条目数
  max-deletion-percent: 20        # 批量删除保护：单轮最多允许删除的本地文件比例（%）
```

参数说明与生效方式：

| 配置项 | 默认值 | 说明与生效方式 |
| --- | --- | --- |
| `enabled` | `false` | 全局总开关。在 WebGUI 或管理 API 中切换后会写入 `config.yaml` 并就地生效，不中断现有连接。 |
| `allowed-roots` | `[]` | 唯一允许创建映射的父目录白名单。留空时网页端无法新建任何映射；修改后需**重启服务**生效。 |
| `reconcile-interval-minutes` | `10` | 定时兜底全量对账的间隔（分钟）；设为 `<= 0` 时回退为 `10`。修改后需重启生效。 |
| `debounce-seconds` | `2` | 本地目录与服务端事件的防抖合并时长（秒）；设为 `<= 0` 时回退为 `2`。修改后需重启生效。 |
| `max-deletions-per-cycle` | `50` | 删除保护绝对数量阈值；单轮触发超过该数量即自动暂停映射并等待人工确认，设为 `<= 0` 回退为 `50`。修改后需重启生效。 |
| `max-deletion-percent` | `20` | 删除保护比例阈值（百分比）；单轮触发超过本地文件总数的该比例即自动暂停，设为 `<= 0` 回退为 `20`。修改后需重启生效。 |

> [!NOTE]
> 多用户或开放注册实例建议在 `config.yaml` 中显式设置 `user.admin-uid` 指定管理员账号，再使用本地目录管理功能。

### 2.3 在网页后台创建并启用映射

1. 管理员登录 WebGUI，进入「**系统设置 → 扩展 → 本地目录 / CLI**」，打开全局总开关。
2. 点击新建映射，按界面表单填写：

| 网页配置项 | 说明 |
| --- | --- |
| **映射名称** | 便于区分的显示名称（例如 `我的笔记库`）。 |
| **所属用户与笔记库** | 选择要同步哪位用户下的哪一个笔记库。 |
| **同步模式** | **只读导出（`readonly`）**：仅从服务端导出到目录，忽略本地改动；**双向同步（`bidirectional`）**：本地新增、修改和删除也会写回服务端并同步到其他设备。 |
| **允许目录与子目录** | 从 `allowed-roots` 中选定父目录（仅配置 1 个时自动选中），填写子目录名（如 `doge`，最终落盘为 `/opt/obsidian-vault/doge`；留空则直接使用该允许根目录）。网页会实时预览最终路径。 |
| **同步内容与排除规则** | 笔记（`includeNotes`）、附件（`includeAttachments`）、文件夹（`includeFolders`）默认开启；库配置（`includeSettings`，即 `.obsidian` 等）默认关闭；可按需配置 `excludePatterns` 忽略规则。 |

3. 先点击「**扫描预览**」（对应动作 `scan`）：只读对比服务端与目标目录，展示预计动作、可能冲突以及是否发生结果截断，**不改动磁盘文件也不改动数据库**。确认无误后点击「**初始化目录**」（对应动作 `adopt`）：建立初始基线并在目标目录写入 `.fns-native-dir/marker.json`，两侧已有内容差异或缺少基线的文件会进入冲突列表，**不会盲目覆盖本地文件内容或修改时间**。
4. 点击「**启用**」（对应动作 `enable`）开始自动同步。
   - **停用（`disable`）**：仅停止自动对账与监听，保留磁盘文件和已有基线，再次启用不会重扫基线。
   - **暂停 / 恢复（`pause` / `resume`）**：可手动暂停，或在触发删除保护、挂载保护时自动暂停并记录 `lastError`；排查修复问题（如恢复 `.fns-native-dir/marker.json`）后点「恢复」即可继续。
   - **删除映射（`DELETE`）**：仅删除服务端里的映射登记、基线与任务记录，**不会删除目录中的普通文件**。

---

## 3. 同步规则、统计口径与安全保护

### 3.1 同步裁决规则

服务端统一按**文件内容校验值**对比（而不是文件的修改时间 `mtime`），每次在服务端当前值、目录当前值与持久化基线之间做三方比较：

| 对比情形 | 只读导出（`readonly`） | 双向同步（`bidirectional`） |
| --- | --- | --- |
| **仅服务端改动** | 写入/更新本地文件 | 写入/更新本地文件 |
| **仅本地目录改动** | 忽略目录改动，不写回服务端 | 经完整业务写入链路写回服务端并广播给其他设备 |
| **两侧都改动或缺少共同基线** | 记为冲突，由人工裁决 | 记为冲突，由人工裁决 |
| **服务端已删除、本地未改** | 先备份本地文件到内置回收目录，再删除 | 先备份本地文件到内置回收目录，再删除 |
| **本地目录已删除、服务端未改** | 自动用服务端内容恢复本地文件 | 将删除写回服务端（进入笔记库回收站） |

- **冲突处理**：共有 4 种处理方式——保留服务端（`keep_server`）、保留本地（`keep_local`，只读模式下禁止选用）、保留双份（`keep_both`）、暂跳过（`skip`）。
- **重命名识别**：若同一内容恰好对应一条消失的服务端路径与一条新出现的本地路径，会自动识别为重命名并保留笔记历史与内部链接；存在多个同名内容候选时不作猜测，转为常规变更/冲突处理。

### 3.2 文件统计口径

映射卡片上的统计数字含义如下（接口对应 `syncedCountsAvailable` 及各计数字段）：

- **已同步文件总数** = 已确认同步的**笔记 + 附件 + 库配置**；**文件夹单独列示，不计入文件总数**。
- 统计的是**已确认建立基线的同步记录**，不包含尚未处理的待办项或冲突项。因此，在只读映射中被本地其他工具临时修改过的文件，只要已有已确认的同步基线记录，仍会计入已同步数量。
- 当查询计数失败或结果不可用时，页面显示「**统计暂不可用**」；只有查询成功且确实没有已同步文件时才显示 `0`。

### 3.3 安全保护与忽略目录

- **目录边界保护**：映射路径必须严格落在 `allowed-roots` 内；创建、写入与软链解析均校验越界，不允许两个映射路径相同或相互嵌套，目标若为符号链接或目录也拒绝文件覆盖。
- **批量删除保护**：应用任何删除前检查单轮删除条目数与比例，超过 `max-deletions-per-cycle` 或 `max-deletion-percent` 时立即暂停映射并记录 `lastError`，避免误删全库。
- **挂载与标记保护**：每轮对账前校验根目录可读且 `.fns-native-dir/marker.json` 存在并与当前映射编号、用户、库匹配；若宿主机磁盘掉线或挂载丢失导致空目录，会立即暂停并阻止批量删除。
- **自动忽略目录与内置回收**：扫描和同步始终跳过 `.fns-native-dir/`、`.git/`、`.trash/` 与旧版 `.fns_state.json`。服务端推送下来的删除动作会把本地原文件移入 `.fns-native-dir/trash/<mappingID>/<timestamp>/` 留存。

---

## 4. 从旧版 `FastNodeSync-CLI` 迁移

> [!IMPORTANT]
> **不要做的事**：
> - 不要让旧版 `FastNodeSync-CLI` 和新的内置双向映射同时运行并写入同一个文件夹。
> - 迁移期间不要清空原有本地目录——通过「初始化目录」建立基线即可平滑接管。

推荐迁移步骤：

1. **先停旧版 CLI**：停用并禁用正在同步同一目录的旧版 Python `FastNodeSync-CLI` 进程、systemd 服务、Docker 容器或定时任务，避免迁移期间发生并发写入。
2. **配置允许目录并建只读映射**：在服务端 `config.yaml` 的 `native-directory.allowed-roots` 填好父目录（Docker 先加好挂载），打开总开关后进入 WebGUI「**系统设置 → 扩展 → 本地目录 / CLI**」。
   - 页面提供旧版迁移辅助：可自动识别当前账号是否仍有在线旧 CLI，并在允许目录内探测候选旧同步目录（最多检查 3 层深度 / 500 个目录）；也可直接把旧版 `config.yaml` 粘贴到页面中在浏览器本地解析，自动抽取笔记库名称、排除规则和同步开关预填表单（不会读取或发送你的真实令牌）。
   - 建议先将同步模式选为**只读导出（`readonly`）**。
3. **扫描预览并初始化目录**：点击「**扫描预览**」确认清单，再点击「**初始化目录**」写入 `.fns-native-dir/marker.json`；若有内容差异会列为冲突，逐一选择保留哪一端或保留双份。
4. **切为正式运行并收尾清理**：点击「**启用**」观察 1–2 个同步周期正常后，按需切换为「**双向同步**」（若原先只用脚本读写单篇笔记，也可改用下一节的内置命令行）；随后彻底卸载旧 `FastNodeSync-CLI` 服务并吊销旧专用令牌。旧目录遗留的 `.fns_state.json` 会被内置同步自动忽略，可按需手动删除。

---

## 5. 内置命令行（`native-dir`）用法

服务端程序本身内置了 `native-dir` 子命令。每条命令通过一次带 Bearer 令牌的 HTTP 请求与运行中的服务端通信，不直接打开数据库、不启动第二守护进程。

- **运行方式**：
  - **二进制部署**：直接执行 `fast-note-sync-service native-dir ...`
  - **Docker 部署**：通过容器内执行：

```bash
docker exec \
  -e FNS_SERVER="http://127.0.0.1:9000" \
  -e FNS_TOKEN="你的_API_令牌" \
  fast-note-sync-service \
  /fast-note-sync/fast-note-sync-service native-dir status
```

- **通用参数与环境变量**：
  - `--server` 或环境变量 `FNS_SERVER`：服务端地址（例如 `https://fns.example.com` 或 `http://127.0.0.1:9000`）。
  - `--token` 或环境变量 `FNS_TOKEN`：API 令牌（建议用环境变量传入，CLI 不会打印或写入磁盘）。
  - `--json`：输出服务端原始 JSON 响应。

### 5.1 令牌权限要求

`FNS_TOKEN` **必须是手动签发的 API 令牌**（在 WebGUI「令牌管理」页面或通过 `POST /api/token` 生成）：

| 命令分组 | 所需账号身份 | 所需令牌权限 | 说明 |
| --- | --- | --- | --- |
| **映射管理命令**（`status`、`scan`、`adopt`、`enable`、`disable`、`rescan`、`pause`、`resume`、`conflicts`、`resolve`） | 生效管理员 | `config_r` / `config_w`（或 `*`） | 非管理员调用返回错误码 `411` |
| **单篇笔记与附件命令**（`note get\|put`、`file get\|put`） | 普通用户即可 | `note_r` / `note_w` / `file_r` / `file_w`（或 `*`） | 直接调用 `/api/note` 与 `/api/file`，无需开启目录同步 |

> [!WARNING]
> 不要把 WebGUI 浏览器登录时拿到的登录令牌用于无头命令行：浏览器登录令牌绑定了网页客户端标识，用于 `native-dir` 时会被鉴权拒绝并提示错误码 `314`。

### 5.2 映射管理命令示例

```bash
export FNS_SERVER="https://fns.example.com"
export FNS_TOKEN="<你的管理员_API_令牌>"

# 查看全局开关、允许根目录及全部映射状态
fast-note-sync-service native-dir status

# 生命周期管理（以映射 ID 1 为例）
fast-note-sync-service native-dir scan --id 1
fast-note-sync-service native-dir adopt --id 1
fast-note-sync-service native-dir enable --id 1
fast-note-sync-service native-dir disable --id 1
fast-note-sync-service native-dir rescan --id 1
fast-note-sync-service native-dir pause --id 1
fast-note-sync-service native-dir resume --id 1

# 查看与处理冲突（支持 keep_server | keep_local | keep_both | skip）
fast-note-sync-service native-dir conflicts --id 1
fast-note-sync-service native-dir resolve --id 1 --conflict 7 --action keep_server
```

### 5.3 单篇笔记与附件读写示例

```bash
export FNS_SERVER="https://fns.example.com"
export FNS_TOKEN="<带读写权限的_API_令牌>"

# 读取与写入笔记（不加 --out 时直接输出到标准输出）
fast-note-sync-service native-dir note get --vault notes --path a.md
fast-note-sync-service native-dir note get --vault notes --path a.md --out ./a.md
fast-note-sync-service native-dir note put --vault notes --path a.md --file ./a.md

# 下载与上传附件（file get 必须指定 --out；附件不存在时直接报错，不会创建空文件）
fast-note-sync-service native-dir file get --vault notes --path attachments/a.png --out ./a.png
fast-note-sync-service native-dir file put --vault notes --path attachments/a.png --file ./a.png
```

---

## 6. 常见错误与排错

| 错误码 / 现象 | 常见原因 | 处理方法 |
| --- | --- | --- |
| **314** | 在 `native-dir` CLI 里误用了浏览器登录拿到的 WebGUI 令牌 | 到 WebGUI「令牌管理」新建手动 API 令牌并赋予对应权限后重试 |
| **411** | 使用非管理员 API 令牌执行了映射管理命令 | 改用 `user.admin-uid` 对应管理员账号签发的 API 令牌 |
| **550** | 指定的映射 ID 不存在 | 运行 `native-dir status` 或到网页端核对实际映射 ID |
| **551** | `native-directory.enabled` 总开关未开启 | 在 WebGUI「系统设置 → 扩展 → 本地目录 / CLI」或 `config.yaml` 中打开开关 |
| **552** | 目录不在 `allowed-roots` 白名单内，或路径包含越界符号链接 | 核对 `config.yaml` 的 `allowed-roots`（修改后需重启）及 Docker 挂载路径 |
| **553** | 新建映射的目标路径与已有映射完全相同或相互包含（嵌套） | 为不同映射指定互不嵌套的子目录 |
| **554** | 映射已建立基线（`initialized=true`），尝试直接修改所属用户、库或目标路径 | 如需更换目标目录或笔记库，先删除原映射登记（不会删磁盘文件）再重建 |
| **555** | 未先执行 `adopt` 就执行 `enable`/`resume`/`rescan`，或只读映射选用了 `keep_local`，或重复提交已处理的冲突 | 先执行「扫描预览」→「初始化目录」；只读映射冲突改选 `keep_server`、`keep_both` 或 `skip` |
| **556** | 冲突记录不存在 | 刷新冲突列表确认该冲突是否已被处理 |
| **映射状态变为 `paused`** | 触发批量删除保护，或挂载丢失 / `.fns-native-dir/marker.json` 校验失败 | 先看映射的 `lastError`，确认磁盘挂载和 `.fns-native-dir/marker.json` 正常，或确认删除范围无误后执行「恢复（`resume`）」 |

更多全局错误码可查阅 [排错与错误码](runbook/troubleshooting.zh-CN.md)。

---

## 7. 附录：管理接口与字段参考（面向脚本与 AI 助手）

### 7.1 鉴权与响应约定

- Web 管理端点路径前缀为 `/api/admin/native-directories*`，需生效管理员权限；当服务端以生产模式运行时还需浏览器登录会话（`x-client: WebGUI`）。
- 命令行管理端点路径前缀为 `/api/cli/native-directories*`，复用普通鉴权路由，接受管理员手动签发的 API 令牌（需含 `config_r` / `config_w` 或 `*`）。
- 所有响应沿用统一 JSON 外壳：`{ "code": 1, "status": true, "message": "...", "data": ... }`。

### 7.2 管理接口清单

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/admin/native-directories` | 获取全局开关、允许根目录及全部映射列表 |
| `GET` | `/api/admin/native-directories/migration-check` | 检测同账号在线旧版 CLI 及 `allowed-roots` 下的候选旧目录（3 层 / 500 目录上限） |
| `GET` | `/api/admin/native-directories/vaults?uid=N` | 列出指定用户的笔记库（仅 WebGUI 管理员使用，独立于 `/api/vault`） |
| `POST` | `/api/admin/native-directories/settings` | 请求体 `{"enabled": true/false}`，持久化并即时生效总开关 |
| `POST` | `/api/admin/native-directories` | 新建目录映射（仅登记，不立即扫描或写盘） |
| `GET` | `/api/admin/native-directories/:id` | 获取单条映射详情与统计计数 |
| `PUT` | `/api/admin/native-directories/:id` | 更新映射设置（已有基线时禁止更改 `uid`、`vaultId` 与目标路径） |
| `DELETE` | `/api/admin/native-directories/:id` | 删除映射登记、基线与任务记录（不删磁盘文件） |
| `POST` | `/api/admin/native-directories/:id/actions` | 执行映射动作：`scan` / `adopt` / `enable` / `disable` / `rescan` / `pause` / `resume`；返回 `{action, mapping, preview?}` |
| `GET` | `/api/admin/native-directories/:id/conflicts` | 列出该映射的冲突项 |
| `POST` | `/api/admin/native-directories/:id/conflicts/:conflictId/actions` | 裁决单条冲突：`keep_server` / `keep_local` / `keep_both` / `skip` |

### 7.3 创建与更新请求字段

| 字段 | 说明与默认值 |
| --- | --- |
| `name` | 映射名称 |
| `uid` | 所属用户 UID |
| `vaultId` | 目标笔记库 ID |
| `mode` | 同步模式：`readonly` 或 `bidirectional` |
| `root` + `relativePath`（或 `path`） | 允许根目录及相对子目录（或完整目标路径，须落在 `allowed-roots` 内） |
| `includeNotes` | 是否同步笔记，默认 `true` |
| `includeAttachments` | 是否同步附件，默认 `true` |
| `includeFolders` | 是否同步文件夹，默认 `true` |
| `includeSettings` | 是否同步库配置，默认 `false` |
| `excludePatterns` | 排除规则列表 |
| `enabled` | 是否启用自动同步（仅在 `adopt` 初始化之后可生效） |

### 7.4 映射状态视图关键字段

`GET /api/admin/native-directories`、`GET /api/admin/native-directories/:id` 及 `POST .../actions` 返回的映射对象包含以下主要状态字段：

- **生命周期状态**：`initialized`（是否已完成初始化）、`status`（运行状态）、`lastScanAt`、`lastSyncAt`、`lastError`。
- **任务与待处理计数**：`pendingCount`、`failedCount`、`conflictCount`。
- **已同步统计**：`syncedCountsAvailable`、`syncedFileCount`、`syncedNoteCount`、`syncedAttachmentCount`、`syncedFolderCount`、`syncedSettingCount`。
  - 当 `syncedCountsAvailable` 为 `true` 时，数字代表已确认的同步基线数量（不含待处理与冲突项；只读映射即使本地文件随后被其他工具修改，原有基线仍计入）。
  - 当 `syncedCountsAvailable` 为 `false` 时，表示本次未能查询到同步计数，上述计数字段均为占位零值 `0`，客户端应显示「统计暂不可用」而不要展示数字 `0`。
- `scan` 与 `adopt` 动作会在响应中额外携带 `preview` 预览清单；已解决（`resolved`）的冲突重复提交处理请求会被拒绝。
