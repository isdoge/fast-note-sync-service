[简体中文](https://github.com/isdoge/fast-note-sync-service/blob/master/README.md) / [English](https://github.com/isdoge/fast-note-sync-service/blob/master/docs/README.en.md) / [日本語](https://github.com/isdoge/fast-note-sync-service/blob/master/docs/README.ja.md) / [한국어](https://github.com/isdoge/fast-note-sync-service/blob/master/docs/README.ko.md) / [繁體中文](https://github.com/isdoge/fast-note-sync-service/blob/master/docs/README.zh-TW.md)

> [!IMPORTANT]
> **This repository is an independently maintained bugfix fork.** The upstream [haierkeys/fast-note-sync-service](https://github.com/haierkeys/fast-note-sync-service) has not been updated since August 2026. This repository was forked by [isdoge](https://github.com/isdoge) from upstream v3.6.1, merges the backlog of upstream PRs and fixes known issues, and evolves independently from here on — version numbers no longer follow upstream. The image and download URLs have changed; see "About This Repository" below.

If you run into problems or have feature requests, please open an [issue](https://github.com/isdoge/fast-note-sync-service/issues/new) in this repository.


<h1 align="center">Fast Note Sync Service</h1>

<p align="center">
    <a href="https://github.com/isdoge/fast-note-sync-service/releases"><img src="https://img.shields.io/github/release/isdoge/fast-note-sync-service?style=flat-square" alt="release"></a>
    <a href="https://github.com/isdoge/fast-note-sync-service/releases"><img src="https://img.shields.io/github/v/tag/isdoge/fast-note-sync-service?label=release-alpha&style=flat-square" alt="alpha-release"></a>
    <a href="https://github.com/isdoge/fast-note-sync-service/blob/master/LICENSE"><img src="https://img.shields.io/github/license/isdoge/fast-note-sync-service?style=flat-square" alt="license"></a>
    <img src="https://img.shields.io/badge/Language-Go-00ADD8?style=flat-square" alt="Go">
</p>

<p align="center">
  <strong>High-performance, low-latency note synchronization, online management, and remote REST API service platform</strong>
  <br>
  <em>Built with Golang + Websocket + React</em>
</p>

<p align="center">
  Data provisioning requires integration with the client plugin: <a href="https://github.com/isdoge/obsidian-fast-note-sync">Obsidian Fast Note Sync Plugin</a>
</p>

<div align="center">
  <div align="center">
    <a href="/docs/images/vault.png"><img src="/docs/images/vault.png" alt="fast-note-sync-service-preview" width="400" /></a>
    <a href="/docs/images/attach.png"><img src="/docs/images/attach.png" alt="fast-note-sync-service-preview" width="400" /></a>
    </div>
  <div align="center">
    <a href="/docs/images/note.png"><img src="/docs/images/note.png" alt="fast-note-sync-service-preview" width="400" /></a>
    <a href="/docs/images/setting.png"><img src="/docs/images/setting.png" alt="fast-note-sync-service-preview" width="400" /></a>
  </div>
</div>

---

## 📌 About This Repository

This repository is an independently maintained fork of [haierkeys/fast-note-sync-service](https://github.com/haierkeys/fast-note-sync-service), maintained by [isdoge](https://github.com/isdoge). Many thanks to the original author HaierKeys for creating this project.

- **Origin**: Forked from upstream v3.6.1, it merges the 13 PRs that were pending upstream at the time and fixes a batch of known issues. See the [changelog](CHANGELOG.en.md) for the complete list.
- **Versioning**: Version numbers increment independently starting from v3.7.0 and no longer follow upstream.
- **Release channels**: Binaries are published only on this repository's [GitHub Releases](https://github.com/isdoge/fast-note-sync-service/releases), and the container image is published only to `ghcr.io/isdoge/fast-note-sync-service`. The in-app update check and download URLs have also been pointed at this repository.
- **Companion plugin**: Pair it with the likewise independently maintained [isdoge/obsidian-fast-note-sync](https://github.com/isdoge/obsidian-fast-note-sync) (v2.6.10 or newer; v2.7.8 or newer fully supports the new features in this release; older plugin versions can still connect). Some fixes only take effect when both the server and the plugin are upgraded.
- **Unchanged**: The original author's copyright attribution and sponsorship information, and the Go module path (`github.com/haierkeys/fast-note-sync-service`); existing configuration files and data directories can be used as they are.
- **Feedback**: Please report issues and feature requests to this repository's [Issues](https://github.com/isdoge/fast-note-sync-service/issues), not to the upstream repository.

### Removed

The following items have been removed in this independently maintained fork. **If you need any of them, please [open an issue](https://github.com/isdoge/fast-note-sync-service/issues/new) and let me know** your use case — I'll consider whether to bring it back.

| Removed | Note | Use instead |
| --- | --- | --- |
| Docker Hub image `haierkeys/fast-note-sync-service` | This repository does not publish to Docker Hub; that image is still the old upstream version | `ghcr.io/isdoge/fast-note-sync-service` |
| Tencent `cnb.cool` image registry and download source | No longer synced to cnb; the one-click script's `--cnb` flag and image-switch menu, and the cnb option in the admin panel, have been removed as well | GitHub |
| Feiniu fnOS `.fpk` installers | No longer built | Docker or binary deployment |
| `ssh://`, `git://`, and `user@host:path` repository URLs for Git sync | These URL forms never actually worked for syncing; saving and validation now reject them with a clear message | `http` / `https` URLs |

### Upgrading from upstream

- **Back up** your data directory and configuration first. On first start, v3.7.0 runs three one-time data migrations (tag index backfill, note size backfill, and second-to-millisecond timestamp conversion). On first start, v3.8.0 also runs a path normalization migration to convert backslashes in historical paths to forward slashes; if the target path is already occupied, the entry containing backslashes is renamed to `*.conflict.<timestamp>.*` and preserved without overwriting or deleting data. For existing MySQL / MariaDB deployments, the first start on v3.8.0 converts path and vault-name columns to case-sensitive binary types (`varbinary(1024)` / `varbinary(255)`) and automatically runs a byte-length precheck beforehand; if any historical path exceeds 1024 UTF-8 bytes (or any vault name exceeds 255 bytes), the precheck reports the specific table name and record ID and aborts migration — shorten the value and start again.
- **Docker**: Change the image to `ghcr.io/isdoge/fast-note-sync-service:latest`; volumes and configuration can stay as they are.
- **v3.8.4 first start** backfills a 128-bit random `revision` token for every existing note, attachment, setting and folder row (SQLite, PostgreSQL and MySQL / MariaDB alike). No manual step is needed, but the first start writes every row once, so back up the database first on large instances.
- **Binary**: Download the package for your platform from this repository's Releases and replace the binary, or re-run the one-click script below.
- **Behavior changes** (excerpt; see the "Changes" and "Security" sections of the changelog for the full list):
  - `trusted-proxies` trusts only loopback addresses by default. For same-host Docker + Nginx deployments with IP-bound tokens, add the gateway address to `trusted-proxies`.
  - API tokens restricted to a specific vault must now include the vault parameter in requests.
  - When the Git-synced repository is on a private network or in `100.64.0.0/10` (e.g., a Gitea accessed via Tailscale), add the address or subnet to `git.allowed-private-hosts`.
  - WebSocket connections with no response at all are closed after about 100 seconds (previously about 75). If connections drop frequently behind Cloudflare Tunnel or similar links, increase `app.ws-ping-wait`.
  - Starting with v3.8.9, system junk files are rejected by default (`.DS_Store`, `Thumbs.db`, `desktop.ini`, and files starting with `._`): when a client uploads such a file it receives error code 444. Files already in the vault are unaffected and can still be deleted. To keep syncing them, set `app.sync-exclude-system-junk` to `false`.

## 🎯 Key Features

* **🧰 Native MCP (Model Context Protocol) Support**:
  * `FNS` can be integrated as an MCP server into compatible AI clients such as `Cherry Studio` and `Cursor`. This enables the AI to read and write your personal notes and attachments, with all changes synchronized across all clients in real-time.
  * Adds 7 knowledge query tools: full-text search, broken links, orphan notes, tags, recent changes, list by prefix, and vault statistics; `note_list` and `file_list` support pagination.
  * Supports connecting to ChatGPT as a connector via the OpenAI Secure MCP Tunnel.
  * Writes and deletes support conditional commits: pass the `revision` you received when reading, and the change is rejected instead of overwritten if someone else has modified the content; also adds note history view / restore and folder listing tools.
  * Administrators can turn the MCP endpoints on or off anytime under Settings → Extensions → MCP Service (`server.mcp-enabled`), applied immediately without restarting.
* **🚀 REST API Support**:
  * Provides standard REST API interfaces to support programmatic CRUD operations on Obsidian notes (e.g., via automation scripts or AI assistant integrations).
  * For details, please refer to the [RESTful API Documentation](REST_API.md) or [OpenAPI Documentation](swagger.yaml).
  * Note and attachment writes and deletes support conditional commits (`baseRevision` / `baseHash`) to avoid overwriting concurrent modifications.
  * A token can query its own effective permissions (`GET /api/user/token-capabilities`), making it easier for clients to find out why a write is rejected.
* **📁 Built-in Native Directory Sync & CLI**:
  * Mirrors vaults into ordinary folders on the server with their original directory layout, so local scripts, tools, or static-site generators on the same host can read and write files directly without a separate sync client. Disabled by default; add allowed folders to `native-directory.allowed-roots` in `config.yaml` (and mount the host folder when using Docker), then enable it under Settings → Extensions → Native Directory / CLI.
  * Supports "Read-only export" and "Bidirectional sync". Concurrent edits on both sides are recorded as conflicts for manual resolution instead of overwriting by modification time; includes mount checks and bulk-deletion protection, and removing a mapping keeps files on disk intact.
  * Includes the `native-dir` CLI subcommand to manage mappings and conflicts, or read and write single notes and attachments by path over HTTP (no directory sync or folder mount needed).
  * Includes a migration guide and online client check for moving from the legacy `FastNodeSync-CLI`; see [Native Directory & CLI documentation (Chinese)](/docs/native-directory.md).
* **💻 Web Admin Panel**:
  * Built-in modern administration interface to easily create users, generate plugin configurations, and manage vaults and note content; vault cards show segmented note vs. attachment space usage with GB/TB scaling and responsive wrapping.
  * Supports WebGUI OIDC login. See the [OIDC login runbook](runbook/OIDC.en.md).
  * Sync logs support filtering by keyword and device name, IME-safe search clear, and a match count indicator; the note history modal adds a dedicated device name column.
  * Expired login tokens are cleaned up automatically every day.
* **🔄 Multi-Device Note Synchronization**:
  * Supports automatic creation of `Vaults`.
  * Supports note management (CRUD), with millisecond-level real-time change distribution to all online devices.
  * System junk files are rejected by default (`.DS_Store`, `Thumbs.db`, `desktop.ini`, and files starting with `._`); set `app.sync-exclude-system-junk` to `false` to turn this off.
* **🖼️ Attachment Sync Support**:
  * Perfectly supports synchronization of non-note files such as images.
  * Supports chunked upload and download for large attachments, with configurable chunk sizes to improve sync efficiency.
* **⚙️ Configuration Sync**:
  * Supports synchronization of `.obsidian` configuration files, plus setting history browsing and one-click rollback.
  * Supports `PDF` reading progress synchronization.
* **📝 Note History**:
  * View historical revision versions of each note via the Web UI or client plugin.
  * (Requires server v1.2+)
* **🗑️ Trash Bin**:
  * Deleted notes automatically go to the trash bin.
  * Supports restoring notes from the trash. (Attachment restoration feature will be added sequentially in the future.)

* **🚫 Offline Synchronization Strategy**:
  * Supports automatic merging of offline note edits. (Requires client plugin configuration)
  * Offline deletions are automatically resolved (re-synced or deleted) upon reconnection. (Requires client plugin configuration)

* **🔗 Sharing Feature**:
  * Easily share or unshare notes.
  * Automatically parses images, audio, video, and other attachments referenced in shared notes.
  * Provides sharing access statistics.
  * Allows password protection for shared notes.
  * Supports generating short URLs for shared notes.
  * The public address used by share links can be updated at runtime without a restart (useful where the public address changes).
* **📂 Folder Sync**:
  * Supports folder synchronization for creation, renaming, moving, and deletion.

* **🌳 Git Automation**:
  * Automatically updates and pushes changes to a remote Git repository when notes or attachments change.
  * Repository URLs support http / https; repositories on private networks must be added to the `git.allowed-private-hosts` whitelist.
  * Automatically releases system memory after tasks complete.
  * Supports subdirectory sandboxes and static-blog publishing (Astro / Firefly): export only a source directory into a target subdirectory, filter by frontmatter, validate posts before export, bundle referenced images into `./assets/`, and fire a deploy webhook after a real push. See the [Firefly blog runbook](runbook/firefly-blog.en.md).

* **☁️ Multi-Storage Backup & One-way Mirror Sync**:
  * Adapts to S3, OSS, R2, WebDAV, local filesystem, and other storage protocols.
  * Supports scheduled full or incremental ZIP archive backups.
  * Supports one-way mirror synchronization of Vault resources to remote storage.
  * Automatically cleans up expired backups with custom retention days.

* **🛡️ Sync Safety Checks & Operations**:
  * Provides bucketed read-only mirror inventories and conditional folder version protection to power one-way mirroring, change previews, and partial cache recovery in newer plugins.
  * Chunked attachment downloads can pin a revision so mid-download modifications are rejected and refetched cleanly without splicing different versions together (legacy clients unchanged).
  * Supports whole-round sync completion reports and exposes optional last-active and last-successful-sync timestamps on online devices.
  * Health checks report unclean-shutdown integrity status and lightweight container resource-limit hints; the container entrypoint forwards stop signals properly for clean shutdowns.
  * Supports safe explicit conflict overrides for large attachments (plugin v2.7.8+), reliable concurrent incremental reads and large-vault ZIP backups, a backup-guarded `cleanup-legacy-settings` CLI command, and independent trash, sync log, and history retention settings.

* **🗄️ Multi-Database Support**:
  * Supports SQLite, PostgreSQL, and MySQL / MariaDB (verified on MySQL 8.4 and MariaDB 11.4), meeting deployment needs from individuals to teams. To store user data such as notes and attachments in PostgreSQL or MySQL / MariaDB, you must also explicitly configure `user-database.type` and connection parameters (when left empty, user data is still written to local SQLite files by default; the MySQL / MariaDB account needs `CREATE DATABASE` privileges).

## ☕ Sponsorship and Support

- This project was created by HaierKeys. If you find it helpful, you can support the original author in the following ways (donations go to the original author and are unrelated to the maintenance of this repository):

  | Ko-fi *Outside China*                                                                            |    | WeChat Pay *China*                             |
  |--------------------------------------------------------------------------------------------------|----|------------------------------------------------|
  | [<img src="/docs/images/kofi.png" alt="BuyMeACoffee" height="150">](https://ko-fi.com/haierkeys) | or | <img src="/docs/images/wxds.png" height="150"> |

  - Sponsor List:
    - <a href="https://github.com/isdoge/fast-note-sync-service/blob/master/docs/Support.en.md">Support.en.md</a>

## ⏱️ Changelog

- ♨️ [Click to View Changelog](CHANGELOG.en.md)

## 🗺️ Roadmap

- [x] Add support for WebSocket `Protobuf` transfer format to enhance synchronization efficiency.
- [x] Isolate and optimize the existing authorization mechanism to improve overall security.
- [x] Add real-time note updates to the Web UI.
- [ ] Add peer-to-peer message transfer between clients (non-notes & attachments, similar to LocalSend; client-side storage is not supported, but server-side is).
- [x] Improve various help documentations.
- [ ] Provide support for more intranet penetration (relay gateway) options.
- [x] Quick deployment plan:
  * Deploy the FNS server by simply providing the server address (public IP) and account credentials.
- [x] Optimize the existing offline note merging scheme and introduce conflict resolution mechanisms.

This roadmap follows the original author's plan. The independently maintained fork will work through the list item by item, checking off each one as it is completed.

> **If you have suggestions for improvement or new ideas, feel free to share them with us by submitting an issue — we will carefully evaluate and adopt suitable ones.**

## 🚀 Quick Deployment

We provide multiple installation methods. We highly recommend using the **One-click Script** or **Docker**.

### Method 1: One-click Script (Recommended)

Automatically detects the system environment and completes the installation and service registration.

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/isdoge/fast-note-sync-service/master/scripts/quest_install.sh)
```


**Main Script Behaviors:**

  * Automatically downloads the Release binary adapted to the current system.
  * Installs to `/opt/fast-note` by default and creates a global shortcut command `fns` in `/usr/local/bin/fns`.
  * Configures and starts Systemd (Linux) or Launchd (macOS) services to enable startup on boot.
  * **Interactive menu**: Running `fns` directly opens an interactive menu with install/upgrade, service control, and auto-start configuration.
  * **Management commands**: `fns [install|uninstall|start|stop|status|update|menu]`

-----

### Method 2: Docker Deployment

The image is published on GitHub Container Registry for linux/amd64, linux/arm64, and linux/arm/v7. The `haierkeys/fast-note-sync-service` image on Docker Hub is the old upstream version — do not mix the two.

#### Docker Run

```bash
# 1. Pull Image
docker pull ghcr.io/isdoge/fast-note-sync-service:latest

# 2. Start Container
docker run -tid --name fast-note-sync-service \
    -p 9000:9000 \
    -v /data/fast-note-sync/storage/:/fast-note-sync/storage/ \
    -v /data/fast-note-sync/config/:/fast-note-sync/config/ \
    ghcr.io/isdoge/fast-note-sync-service:latest
```

#### Docker Compose

Create the `docker-compose.yaml` file:

```yaml
version: '3'
services:
  fast-note-sync-service:
    image: ghcr.io/isdoge/fast-note-sync-service:latest
    container_name: fast-note-sync-service
    restart: always
    ports:
      - "9000:9000"  # RESTful API & WebSocket port (where /api/user/sync is the WebSocket interface address)
    volumes:
      - ./storage:/fast-note-sync/storage  # Data storage
      - ./config:/fast-note-sync/config    # Configuration files
```

Start the service:

```bash
docker compose up -d
```

-----

### Method 3: Manual Binary Installation

Download the latest version for your system from [Releases](https://github.com/isdoge/fast-note-sync-service/releases), extract it, and run:

```bash
./fast-note-sync-service run -c config/config.yaml
```

### Method 4: Remote Deployment Script

Run `scripts/remote_deploy.sh` locally and provide the server address and SSH account to deploy to a remote Linux server. Both binary + systemd and Docker Compose deployments are supported; see the [remote deployment guide](/docs/runbook/remote-deploy.en.md).

```bash
./scripts/remote_deploy.sh 203.0.113.10 -u root
```

## 📖 User Guide

1.  **Access Admin Panel**:
    Open `http://{Server_IP}:9000` in your browser.
2.  **Initial Setup**:
    Register an account on your first visit. *(To disable registration, set `user.register-is-enable: false` in the configuration file)*
3.  **Configure Client**:
    Log in to the admin panel and click **"Copy API Config"**.
4.  **Connect to Obsidian**:
    Open the Obsidian plugin settings page and paste the configuration information you just copied.


## ⚙️ Configuration Description

The default configuration file is `config.yaml`. The application automatically searches in the **root directory** or the **config/** directory.

View the complete configuration example: [config/config.yaml](https://github.com/isdoge/fast-note-sync-service/blob/master/config/config.yaml)

More documentation:
- [Configuration reference](/docs/runbook/configuration.en.md)
- [Reverse proxy and private network access](/docs/runbook/reverse-proxy.en.md)
- [Upgrade guide](/docs/runbook/upgrade.en.md)
- [Troubleshooting and error codes](/docs/runbook/troubleshooting.en.md)
- [Remote deployment](/docs/runbook/remote-deploy.en.md)
- [Publishing to a Firefly blog (loopback Git gateway)](/docs/runbook/firefly-blog.en.md)
- [Built-in native directory & CLI (Chinese)](/docs/native-directory.md)

## 🌐 Nginx Reverse Proxy Example

View the complete configuration example: [https-nginx-example.conf](https://github.com/isdoge/fast-note-sync-service/blob/master/scripts/https-nginx-example.conf)

## 🧰 MCP (Model Context Protocol) Support

FNS now natively supports **MCP (Model Context Protocol)** and provides both **SSE** and **StreamableHTTP** transport protocols.

You can integrate FNS as an MCP server directly into compatible AI clients like Cherry Studio, Cursor, Claude Code, and hermes-agent. Once integrated, the AI will gain the ability to read and write your personal notes and attachments. In addition, all modifications made via MCP will be synchronized to your client devices in real-time via WebSocket.

For OAuth-protected MCP deployments with Stytch, see [runbook/mcp-oauth-stytch.md](runbook/mcp-oauth-stytch.md) ([简体中文](runbook/mcp-oauth-stytch.zh-CN.md), [繁體中文](runbook/mcp-oauth-stytch.zh-TW.md)).

Administrators can enable or disable MCP endpoints anytime in WebGUI under Settings → Extensions → MCP Service (`server.mcp-enabled`); changes apply immediately without restarting.

### Common Request Header Parameters

The following request headers are supported regardless of the transport mode used:

- **Authorization Header**: `Authorization: Bearer <Your API Token>` (obtained from the Copy API Config option in the WebGUI)
- **Optional Header**: `X-Default-Vault-Name: <Vault Name>` (specifies the default Vault name for MCP operations if no `vault` parameter is provided during a tool call)
- **Optional Header**: `X-Client: <Client Type>` (the type of client connecting to MCP, e.g., `Cherry Studio`, `OpenClaw`)
- **Optional Header**: `X-Client-Version: <Client Version>` (the version of the client connecting, e.g., `1.1`)
- **Optional Header**: `X-Client-Name: <Client Name>` (the name of the client connecting, e.g., `Mac`)

---

### Integration Config: StreamableHTTP Mode (Recommended)

StreamableHTTP is the standard transport protocol in the MCP ecosystem. A single endpoint can handle all requests, making it more firewall-friendly. It is natively supported by newer MCP clients (such as Claude Code and hermes-agent).

- **Interface Address**: `http://<Your_Server_IP_or_Domain>:<Port>/api/mcp`
- **Request Method**: `POST` (send requests/notifications), `GET` (listen for server-side push notifications), `DELETE` (terminate sessions)

#### Example: Claude Code / hermes-agent / Cursor, etc.

*(Note: Please replace `<ServerIP>`, `<Port>`, `<Token>`, and `<VaultName>` with your actual information)*

```json
{
  "mcpServers": {
    "fns": {
      "url": "http://<ServerIP>:<Port>/api/mcp",
      "type": "http",
      "headers": {
        "Content-Type": "application/json",
        "Authorization": "Bearer <Token>",
        "X-Default-Vault-Name": "<VaultName>",
        "X-Client": "<Client>",
        "X-Client-Version": "<ClientVersion>",
        "X-Client-Name": "<ClientName>"
      }
    }
  }
}
```

---

### Integration Config: SSE Mode (Backward Compatible)

SSE mode is the legacy transport protocol. It is fully retained to maintain backward compatibility, suitable for MCP clients that only support SSE (such as Cherry Studio).

- **Interface Address**: `http://<Your_Server_IP_or_Domain>:<Port>/api/mcp/sse`

#### Example: Cherry Studio / Cline, etc.

*(Note: Please replace `<ServerIP>`, `<Port>`, `<Token>`, and `<VaultName>` with your actual information)*

```json
{
  "mcpServers": {
    "fns": {
      "url": "http://<ServerIP>:<Port>/api/mcp/sse",
      "type": "sse",
      "headers": {
        "Content-Type": "application/json",
        "Authorization": "Bearer <Token>",
        "X-Default-Vault-Name": "<VaultName>",
        "X-Client": "<Client>",
        "X-Client-Version": "<ClientVersion>",
        "X-Client-Name": "<ClientName>"
      }
    }
  }
}
```

## 🔗 Clients, Client Plugins & Collaboration Projects

* Obsidian Fast Note Sync Plugin
  * [Obsidian Fast Note Sync Plugin](https://github.com/isdoge/obsidian-fast-note-sync)
* Third-Party Clients
  * [FastNodeSync-CLI](https://github.com/Go1c/FastNodeSync-CLI) A command-line client implemented in Python based on the FNS WebSocket synchronization protocol. It enables real-time, bi-directional sync, suitable for GUI-less Linux server environments (such as OpenClaw), providing the same sync capabilities as the Obsidian desktop and mobile clients.
  * [go-fast-note-sync](https://github.com/erichll/go-fast-note-sync) A Go CLI background synchronization daemon implemented in Go based on the FNS WebSocket sync protocol, primarily targetting headless Linux environments while also supporting macOS and Windows.
  * [Fast-note-sync-docker](https://github.com/youpingfang/obsidian-note-sync-docker) A rapid containerized deployment solution based on Docker, Python, and the FNS WebSocket sync protocol to sync vaults and configuration files to a remote server.
* Collaboration Projects
  * [Share to Save](https://github.com/chenxiccc/Obsidian-Share-to-Save) An Obsidian plugin that automatically downloads shared web page URLs as Markdown notes.
