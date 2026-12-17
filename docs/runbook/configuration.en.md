# Configuration reference

> [!TIP]
> - **For users**: This page lists many options. You do not need to edit everything by hand — share this document and your deployment goals with an AI assistant so it can check and update `config.yaml` for you.
> - **For AI assistants**: Read and back up the current `config.yaml` before making edits; modify only the required fields without touching unrelated secrets or database settings; never log, print, or commit real keys, passwords, or tokens; confirm which changes require a restart and ask the user before restarting the service.

This reference follows the 3.8.0 implementation in `internal/config/*.go`, `internal/app/config.go`, and `config/config.yaml`. Defaults below are the values actually applied by code, not inferred from comments. Relative paths start at the service working directory. Durations support `s`, `m`, `h`, and this project's `d` extension.

## Security checks before deployment

- Generate a key with `openssl rand -base64 32` and set `security.auth-token-key`; do not keep the default. Changing it invalidates existing tokens. Without a stable signing key, existing user and share tokens still become invalid when the machine identity changes; after setting `security.token-signing-key` (or keeping the auto-generated `storage/token-signing.key`), tokens issued from then on no longer depend on the machine identity.
- Set `security.share-token-key` to a separate random value as well.
- Set `user.register-is-enable: false` unless public registration is required.
- Prefer setting `user.admin-uid` to the intended administrator UID during deployment. `0` means no explicit admin is configured: the user with the smallest existing UID is then treated as the administrator (nobody, if there are no users), which keeps single-user deployments working without configuration. Multi-user or open-registration instances must set it explicitly, otherwise every login except the earliest-registered user loses admin access. With `admin-uid: 0`, registration also stops accepting new users once any user exists, even when registration is enabled.
- `server.trusted-proxies` trusts only loopback proxies by default. For a proxy on another host or a container gateway, add the source IP/CIDR actually observed by the application. Do not use `0.0.0.0/0`.
- WebGUI login tokens bind to IP and UA by default. Disable `webgui-login-token-bind-ip` if the access path changes client IPs, or `webgui-login-token-bind-ua` if a proxy rewrites UA and causes error 313. Each switch disables its corresponding check.
- Changing a user's password does not automatically revoke already-issued login tokens or API tokens for that user; to invalidate old tokens, revoke them manually on the WebGUI "API Tokens" page (revoking immediately disconnects active sync connections and real-time event streams).

## server

| Key | Type | Default | Purpose and when to change |
| --- | --- | --- | --- |
| `run-mode` | string | `release` | Gin mode: `release` or `debug`; use `debug` for debugging. |
| `http-port` | string | `:9000` | Main HTTP/WebSocket listen address; change for port conflicts or a specific interface. |
| `read-timeout` | int seconds | `60` | HTTP read timeout. |
| `write-timeout` | int seconds | `60` | HTTP write timeout. |
| `private-http-listen` | string | Empty, disabled | Private monitoring/metrics listener, for example `:9090`. |
| `mcp-enabled` | bool | `true` | Enable `/api/mcp` and `/api/mcp/sse`; toggle in WebGUI under Extensions → MCP Service, applied immediately without restarting. |
| `mcp-sse-ping-interval` | int seconds | `30` | MCP SSE keepalive interval. |
| `mcp-disable-localhost-protection` | bool | `false` | Disable MCP localhost DNS-rebinding protection only for a trusted local proxy/Tunnel preserving the public Host, when MCP is not exposed to untrusted local clients. |
| `webgui-port` | string | Empty, disabled | Independent WebGUI listener, for example `:9001`. |
| `share-port` | string | Empty, disabled | Independent share-page listener, for example `:9002`. |
| `share-base-url` | string | Empty | Public share base URL when independent WebGUI and share ports are both used. |
| `ext-api-url` | string | Empty | Public API URL used by WebGUI when it differs from the internal listener. |
| `cors-allowed-origins` | string[] | Empty; inferred from `ext-api-url` | Explicit CORS Origin allowlist. |
| `trusted-proxies` | string[] | `[]`; loopback only | Proxy IPs/CIDRs trusted for forwarded host, scheme, and client IP. |
| `custom-response-headers` | map | Empty | Custom headers added to every response. |

## app

| Key | Type | Default | Purpose and when to change |
| --- | --- | --- | --- |
| `default-page-size` | int | `10` | Default page size. |
| `max-page-size` | int | `100` | Maximum page size. |
| `default-context-timeout` | int seconds | `60` | Default request context timeout. |
| `temp-path` | path | `storage/temp` | Temporary upload directory. |
| `is-return-sussess` | bool | `false` | Return success detail messages; the misspelled key name is intentional. |
| `soft-delete-retention-time` | duration | `90d` | Soft-deleted note retention; `0` keeps forever. |
| `sync-log-retention-time` | duration | `30d` | Sync log retention. |
| `history-keep-versions` | int | `100` | History versions per note; explicit `0` disables cleanup. |
| `history-save-delay` | duration | `10s` | Delay before saving history. |
| `upload-session-timeout` | duration | `1d` | Upload session recovery window. |
| `file-chunk-size` | size | `512KB` | File upload/download chunk size. |
| `download-session-timeout` | duration | `1h` | Download session timeout. |
| `sync-down-chunk-num` | int | `200` | Entries per download page. |
| `sync-up-chunk-num` | int | `100` | Entries per upload batch. |
| `pipeline-window-up` | int | `8` | pv2 upload pipeline, clamped to 0–32; `0` restores stop-and-wait. |
| `pipeline-window-down` | int | `4` | pv2 download pipeline, clamped to 0–16; `0` restores stop-and-wait. |
| `worker-pool-max-workers` | int | `100` | Maximum worker goroutines. |
| `worker-pool-queue-size` | int | `1000` | Worker queue capacity. |
| `write-queue-capacity` | int | `1000` | Write queue capacity per user. |
| `write-queue-timeout` | duration | `30s` | Write queue operation timeout. |
| `write-queue-idle-time` | duration | `10m` | Idle write queue cleanup interval. |
| `ws-read-max-payload-size` | size | `128MB` | Maximum inbound WebSocket payload. |
| `ws-write-max-payload-size` | size | `128MB` | Maximum outbound WebSocket payload. |
| `ws-parallel-enabled` | bool | `true` | Parallel WebSocket processing. |
| `ws-parallel-golimit` | int | `3` | Per-connection parallel goroutine limit. The sample YAML explicitly overrides this to `5`. |
| `ws-check-utf8-enabled` | bool | `true` | WebSocket UTF-8 validation. |
| `ws-compression-enabled` | bool | `true` | WebSocket compression. |
| `ws-compression-level` | int | `1` | Compression level 1–9. |
| `ws-compression-threshold` | int bytes | `512` | Minimum payload to compress. |
| `ws-write-timeout` | int seconds | `10` | Application write deadline; explicit `0` disables it. |
| `ws-ping-interval` | int seconds | `25` | WebSocket ping interval; code requires a positive value. Adjust with the next setting for idle Tunnel disconnects. |
| `ws-ping-wait` | int seconds | `60` | Inbound liveness timeout followed by a grace period; try `180` for Cloudflare Tunnel. This only delays reconnection when pongs are continuously lost. |
| `sync-exclude-system-junk` | bool | `true` | Refuse to create, modify, upload or rename-to system junk files (`.DS_Store`, `Thumbs.db`, `desktop.ini`, and names starting with `._`). Junk entries already in a vault stay readable, downloadable and deletable. Set to `false` to sync them as before. |
| `container-in-place-upgrade` | bool | `true` | Allow one-click in-place binary upgrades from WebGUI or the plugin when running in a Docker/Podman container (hot-reloadable). Enabled by default; normal container/host restarts keep the upgraded binary, so update the image tag before recreating the container later. Set to `false` to reject container in-place upgrades with code 540. |
| `pull-source` | string | `auto` | Update source: `auto` or `github`; legacy values fall back to GitHub. |
| `pull-release-channel` | string | `stable` | Update channel `stable` or `beta`; supported by code but absent from the sample YAML. |
| `fts-bleve-enabled` | bool | `true` | Bleve full-text search; automatically disabled on 32-bit ARM. |
| `fts-bleve-store-raw` | bool | `false` | Store original text in the index; false uses less disk but does not store text for highlighting. |

## security

| Key | Type | Default | Purpose and when to change |
| --- | --- | --- | --- |
| `auth-token-key` | string | `fast-note-sync-Auth-Token` | Part of the user-token signing key; replace before deployment. |
| `token-signing-key` | string | Empty | Stable signing seed for all user and share tokens. When set, tokens no longer derive from the machine identity and survive container rebuilds, OS reinstallation and machine migration. When empty, first startup generates `storage/token-signing.key` (mode 600); tokens issued after that also survive migration as long as the file is kept. Tokens issued under the machine-ID scheme before this was enabled still become invalid on a machine with a different ID. |
| `token-expiry` | duration | `365d` | Default lifetime in the low-level JWT issuer. Manual tokens use requested `expiredDays`; WebGUI tokens use the dedicated setting below for their database expiry. Must be positive and representable. |
| `share-token-key` | string | `fns` | Part of the share-token signing key; replace before deployment. |
| `share-token-expiry` | duration | `30d` | Share token lifetime. |
| `webgui-login-token-expiry` | duration | `7d` | WebGUI login token lifetime. |
| `webgui-login-token-bind-ip` | bool | `true` | Bind WebGUI tokens to client IP. |
| `webgui-login-token-bind-ua` | bool | `true` | Bind WebGUI tokens to User-Agent. |
| `strict-empty-protocol` | bool | `false` | Strictly reject token scopes whose protocol dimension is empty (whole-string empty scope or `p:` with no value); such scopes act as wildcards by default and are denied when enabled. Verification-side only; newly issued tokens no longer produce an empty protocol dimension. Before enabling, run `SELECT id, uid, scope FROM auth_token WHERE scope = '' OR scope LIKE 'p: %';` to confirm no legacy rows. |
| `share-base-url-token` | string | Empty | Optional static token for the runtime share base URL admin endpoints (`POST/GET /api/admin/share-base-url`). When set, an external dynamic-address notifier can push the latest public base URL with `Authorization: Bearer <token>` or the `X-Share-Base-Url-Token` header (empty value clears the override and falls back to `server.share-base-url`) without an admin login token or a config edit + restart. When empty, only the effective admin may call them. The static token may push (POST) and clear the override, but reading it back (GET) stays admin-only; the token is compared in constant time and never logged. |

## database and user-database

Both sections use the same structure. When `user-database.type` is empty or omitted, the code default treats it as `sqlite`, regardless of the main database type: user data is written to SQLite files under the startup working directory at `storage/database/db_<repository key>.sqlite3` (for example `db_user_1.sqlite3` for notes and tags, `db_user_file_1.sqlite3` for attachments, with separate files for folders, vaults, settings, Git sync, backups, storage, shares, and sync logs; the main database keeps only primary models such as users and tokens). To store user data in MySQL/MariaDB/PostgreSQL, set `user-database.type` and the connection parameters explicitly: MySQL/MariaDB creates a `user_<uid>` database per user (`CREATE DATABASE IF NOT EXISTS`; the account needs database-creation privileges); PostgreSQL creates a `user_<uid>` schema in the configured database (`CREATE SCHEMA IF NOT EXISTS`; the account needs schema-creation privileges on that database, or must be its owner/superuser). MySQL / MariaDB is verified on MySQL 8.4 and MariaDB 11.4, using case-sensitive `varbinary(1024)` for path and path-hash columns (1024 UTF-8 byte limit) and `varbinary(255)` for vault-name columns; on existing instances upgrading from `<=3.7.0`, first startup automatically runs a byte-length precheck before altering columns, and if any row exceeds the limit, it fails with `mysql upgrade precheck failed` naming the database, table, column, and sample ID without modifying the schema.

| Key | Type | database default | user-database default | Purpose |
| --- | --- | --- | --- | --- |
| `type` | string | `sqlite` | Empty (treated as `sqlite`) | `sqlite` / `postgres` / `mysql` (also set `mysql` for MariaDB). |
| `path` | path | `storage/database/db.sqlite3` | Empty | SQLite file. |
| `host` | string | Empty | Empty | Network database host. |
| `port` | int | `0` | `0` | Network database port. |
| `username` / `password` | string | Empty | Empty | Database credentials. |
| `name` | string | Empty | Empty | Database name. |
| `ssl-mode` | string | Empty | Empty | PostgreSQL SSL mode. |
| `table-prefix` | string | Empty | Empty | Table prefix. |
| `schema` | string | Empty | Empty | PostgreSQL schema. The sample YAML explicitly sets user-database to `public`; this is not the code default. |
| `auto-migrate` | bool | `true` | `true` | Automatic schema migration. |
| `charset` | string | Empty | Empty | Backend character set. |
| `parse-time` | bool | `false` | `false` | MySQL time parsing; the sample YAML explicitly enables it. |
| `max-open-conns` | int | `100` | `100` | Maximum open connections; explicit `0` is unlimited. |
| `max-idle-conns` | int | `10` | `10` | Maximum idle connections; explicit `0` keeps none. |
| `conn-max-lifetime` | duration | `30m` | `30m` | Connection reuse lifetime. |
| `conn-max-idle-time` | duration | `10m` | `10m` | Connection idle lifetime. |
| `enable-write-queue` | bool | `true` | `true` | Asynchronous write queue. |
| `max-write-concurrency` | int | `0` | `0` | Concurrent writes when the queue is disabled; zero or negative is unlimited. |

## Remaining sections

### log / user / tracer

| Key | Type | Default | Purpose and when to change |
| --- | --- | --- | --- |
| `log.level` | string | `warn` | `debug`, `info`, `warn`, or `error`; temporarily lower it for diagnostics. |
| `log.file` | path | `storage/logs/log.log` | Log file path. |
| `log.production` | bool | `false` | JSON logs when true; the sample YAML explicitly enables it. |
| `user.register-is-enable` | bool | `false` | Registration switch; the sample YAML explicitly enables it. |
| `user.admin-uid` | int | `0` | `0` means no explicit admin: the smallest existing UID is treated as administrator (nobody if no users exist); set it explicitly on multi-user instances. A nonzero value passes only that UID. Also limits registration once users exist. |
| `tracer.enabled` | bool | `true` | Request tracing. |
| `tracer.header` | string | `X-Trace-ID` | Trace ID request header. |

### short-link

| Key | Type | Default | When to change |
| --- | --- | --- | --- |
| `base-url` | string | `https://sink.cool` | Use another short-link service. |
| `api-key` | string | `SinkCool` | Set the actual service API key. |
| `password` | string | Empty | Short-link access password. |
| `cloaking` | bool | `false` | Short-link cloaking. |

### storage

| Key | Type | Default | Purpose and when to change |
| --- | --- | --- | --- |
| `local-fs.is-enable` | bool | `false` | Local filesystem storage. |
| `local-fs.httpfs-is-enable` | bool | `true` | Direct HTTP access to local files. |
| `local-fs.save-path` | path | `storage/uploads` | Local file directory. |
| `aliyun-oss.is-enable` | bool | `true` | Allow Aliyun OSS storage configurations; connection details are maintained in WebGUI. |
| `aws-s3.is-enable` | bool | `true` | Allow AWS S3 configurations. |
| `cloudflare-r2.is-enable` | bool | `true` | Allow Cloudflare R2 configurations. |
| `minio.is-enable` | bool | `true` | Allow MinIO configurations. |
| `webdav.is-enable` | bool | `true` | Allow WebDAV configurations. |

### git / webgui / cloudflare

| Key | Type | Default | Purpose and when to change |
| --- | --- | --- | --- |
| `git.name` | string | `FNS Service` | Git commit author name. |
| `git.email` | string | `fns@email.com` | Git commit email; set the deployer's identity. |
| `git.allowed-private-hosts` | string[] | `[]` | Private HTTP(S) Git allowlist; matching rules are in the reverse-proxy/private-network guide. |
| `webgui.font-set` | string | Empty | Empty uses the default, `local` uses local fonts, or set a font URL; the sample YAML explicitly uses `local`. |
| `cloudflare.enabled` | bool | `false` | Built-in Cloudflare Tunnel. |
| `cloudflare.token` | string | Empty | Tunnel token; required when enabled. |
| `cloudflare.log-enabled` | bool | `false` | Also write `storage/logs/cloudflared_tunnel.log`. |

### oauth (MCP OAuth)

| Key | Type | Default | Purpose and when to change |
| --- | --- | --- | --- |
| `enabled` | bool | `false` | MCP OAuth switch. |
| `resource` | string | Empty | Protected resource identifier; required when enabled. |
| `authorization-servers` | string[] | Empty | Authorization servers; at least one when enabled. |
| `jwks-url` / `issuer` | string | Empty | JWT public-key URL and issuer; required when enabled. |
| `audience` | string[] | Empty | Allowed audiences. |
| `scopes-supported` | string[] | `notes:read`, `notes:write`, `notes:purge`, `files:read`, `files:write`, `files:purge`, `vaults:read`, `vaults:write` | Supported scopes. `vaults:read` maps to vault reading only (no implicit note read anymore); `vaults:write`, `notes:purge`, and `files:purge` cover vault management and recycle-bin purging. |
| `required-scopes` | string[] | `notes:read`, `files:read`, `vaults:read` | Required scopes. |
| `resource-name` | string | Empty | Resource display name. |
| `allow-static-fns-token` | bool | `true` | Also accept static FNS tokens. |
| `default-client` / `default-client-name` | string | `ChatGPT` | Default client ID/name. |
| `default-client-version` | string | Empty | Default client version. |
| `default-vault-name` | string | Empty | Default mapped vault. |
| `vaults` | string[] | Empty | Vault allowlist for OAuth-authenticated MCP access; empty = unrestricted (all vaults of the mapped user). Once configured, OAuth connectors only access the listed vaults; affects the OAuth path only, static tokens keep their own vault limits. |
| `default-fns-scope` | string | Empty | Default FNS scope. A scope containing `p:*` or `f:*` triggers a startup security notice. |
| `subject-mapping.mode` | string | `email_or_fixed_uid` | `email`, `fixed_uid`, or `email_or_fixed_uid`. |
| `subject-mapping.claim` | string | `email` | Email mapping claim. |
| `subject-mapping.fixed-uid` | int64 | `0` | Fixed mapping UID. |
| `stytch.enabled` | bool | `false` | Stytch hosted authentication. |
| `stytch.kind` | string | `consumer` | `consumer` or `b2b`. |
| `stytch.domain` / `project-id` / `secret` | string | Empty | Required when Stytch is enabled. |
| `stytch.user-id` | string | Empty | Stytch user ID. |
| `stytch.user-id-prefix` | string | `fns:` | Prefix for automatically created users. |
| `stytch.organization-id` / `member-id` | string | Empty | Required for B2B. |

### oidc (WebGUI SSO)

OIDC supports legacy top-level single-provider keys and `providers[]`. Shared keys default as follows: `display-name: Login with OIDC`, `callback-path: /api/user/auth/oidc/callback`, `scopes: openid, profile, email`, and `auto-register: false`. `issuer`, `client-id`, `client-secret`, and `redirect-url` default to empty and are required when enabled. `oidc.enabled` defaults to `false`. Provider `id` defaults to `default`; multiple providers need explicit IDs containing only letters, digits, underscores, or hyphens. A non-default provider's default callback path ends in `/id`.

`user-mapping`, globally or per provider, defaults to `subject-claim: sub`, `email-claim: email`, `username-claim: preferred_username`, and `display-name-claim: name`. See the [OIDC runbook](OIDC.en.md) for full examples.

### attachment-static

| Key | Type | Default | Purpose and when to change |
| --- | --- | --- | --- |
| `is-enable` | bool | `false` | Token-free static attachment entry; enable only for an explicit static-proxy requirement. |
| `allowed-vaults` | map[string][]string | Empty | UID-to-vault allowlist; access remains disabled without it. |
| `allowed-types` | string[] | Empty | Allowed file extensions; access remains disabled without it. |

### native-directory

Built-in native directory sync settings. See [docs/native-directory.md](../native-directory.md) (Chinese) for the full lifecycle, reconciliation rules, and CLI usage.

| Key | Type | Default | Purpose and when to change |
| --- | --- | --- | --- |
| `enabled` | bool | `false` | Global master switch, disabled by default; can be toggled in WebGUI under Settings → Extensions → Native Directory / CLI and applies in place. |
| `allowed-roots` | string[] | `[]` | Allowlist of host/container root directories where mappings may be created; empty disables mapping creation, changes require a restart. |
| `reconcile-interval-minutes` | int minutes | `10` | Periodic fallback full-reconciliation interval; values `<= 0` fall back to `10` minutes. |
| `debounce-seconds` | int seconds | `2` | Debounce window coalescing local watcher and server mutation events; values `<= 0` fall back to `2` seconds. |
| `max-deletions-per-cycle` | int | `50` | Bulk-deletion guard item limit; pauses the mapping for confirmation when exceeded in one cycle, values `<= 0` fall back to `50`. |
| `max-deletion-percent` | int | `20` | Bulk-deletion guard percentage limit; pauses the mapping for confirmation when exceeded in one cycle, values `<= 0` fall back to `20`. |
