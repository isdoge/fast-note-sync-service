[简体中文](https://github.com/isdoge/fast-note-sync-service/blob/master/README.md) / [English](https://github.com/isdoge/fast-note-sync-service/blob/master/docs/README.en.md) / [日本語](https://github.com/isdoge/fast-note-sync-service/blob/master/docs/README.ja.md) / [한국어](https://github.com/isdoge/fast-note-sync-service/blob/master/docs/README.ko.md) / [繁體中文](https://github.com/isdoge/fast-note-sync-service/blob/master/docs/README.zh-TW.md)

> [!IMPORTANT]
> **이 저장소는 독립적으로 유지 관리되는 수정판입니다.** 업스트림 [haierkeys/fast-note-sync-service](https://github.com/haierkeys/fast-note-sync-service)는 2026년 8월 이후 업데이트되지 않고 있습니다. 이 저장소는 [isdoge](https://github.com/isdoge)가 업스트림 v3.6.1에서 포크하여, 밀려 있던 PR을 병합하고 알려진 문제를 수정한 것으로, 이후에는 독립적으로 발전하며 버전 번호는 업스트림을 따르지 않습니다. 이미지와 다운로드 주소도 변경되었습니다. 자세한 내용은 아래의 '이 저장소에 대해'를 참고하세요.

문제나 요청 사항이 있으면 이 저장소에 [issue](https://github.com/isdoge/fast-note-sync-service/issues/new)를 생성해 주세요.


<h1 align="center">Fast Note Sync Service</h1>

<p align="center">
    <a href="https://github.com/isdoge/fast-note-sync-service/releases"><img src="https://img.shields.io/github/release/isdoge/fast-note-sync-service?style=flat-square" alt="release"></a>
    <a href="https://github.com/isdoge/fast-note-sync-service/releases"><img src="https://img.shields.io/github/v/tag/isdoge/fast-note-sync-service?label=release-alpha&style=flat-square" alt="alpha-release"></a>
    <a href="https://github.com/isdoge/fast-note-sync-service/blob/master/LICENSE"><img src="https://img.shields.io/github/license/isdoge/fast-note-sync-service?style=flat-square" alt="license"></a>
    <img src="https://img.shields.io/badge/Language-Go-00ADD8?style=flat-square" alt="Go">
</p>

<p align="center">
  <strong>고성능, 저지연 노트 동기화, 온라인 관리, 원격 REST API 서비스 플랫폼</strong>
  <br>
  <em>Golang + Websocket + React 기반</em>
</p>

<p align="center">
  데이터 제공은 클라이언트 플러그인과 함께 사용해야 합니다: <a href="https://github.com/isdoge/obsidian-fast-note-sync">Obsidian Fast Note Sync Plugin</a>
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

## 📌 이 저장소에 대해

이 저장소는 [haierkeys/fast-note-sync-service](https://github.com/haierkeys/fast-note-sync-service)의 독립 유지 관리 버전이며, 관리자는 [isdoge](https://github.com/isdoge)입니다. 이 프로젝트를 만들어 준 원작자 HaierKeys에게 감사드립니다.

- **유래**: 업스트림 v3.6.1에서 포크하여 당시 처리되지 않던 13개의 PR을 병합하고 알려진 문제들을 수정했습니다. 전체 목록은 [업데이트 로그](/docs/CHANGELOG.ko.md)를 참고하세요.
- **버전 번호**: v3.7.0부터 독립적으로 증가하며 업스트림을 따르지 않습니다.
- **배포 채널**: 바이너리는 이 저장소의 [GitHub Releases](https://github.com/isdoge/fast-note-sync-service/releases)에만, 컨테이너 이미지는 `ghcr.io/isdoge/fast-note-sync-service`에만 게시됩니다. 프로그램 내 업데이트 확인 및 다운로드 주소도 이 저장소를 가리키도록 변경되었습니다.
- **함께 사용할 플러그인**: 마찬가지로 독립적으로 유지 관리되는 [isdoge/obsidian-fast-note-sync](https://github.com/isdoge/obsidian-fast-note-sync)(v2.6.10 이상. 이번 버전의 새 기능을 모두 사용하려면 v2.7.8 이상을 권장하며, 이전 버전 플러그인도 계속 연결할 수 있습니다)와 함께 사용하세요. 일부 수정 사항은 서버와 플러그인을 모두 업그레이드해야 적용됩니다.
- **변경되지 않는 것**: 원작자의 저작권 표시와 후원 정보, Go module 경로(`github.com/haierkeys/fast-note-sync-service`). 기존 구성 파일과 데이터 디렉터리는 그대로 사용할 수 있습니다.
- **피드백**: 문제와 요청 사항은 이 저장소의 [Issues](https://github.com/isdoge/fast-note-sync-service/issues)에 올려 주세요. 업스트림 저장소에는 올리지 마세요.

### 제거된 내용

다음 항목들은 독립 유지 관리 버전에서 제거되었습니다. **이 중 필요한 것이 있다면 [issue](https://github.com/isdoge/fast-note-sync-service/issues/new)를 열어 사용 사례를 알려주세요.** 복원 여부를 검토하겠습니다.

| 제거됨 | 설명 | 대신 사용 |
| --- | --- | --- |
| Docker Hub 이미지 `haierkeys/fast-note-sync-service` | 이 저장소는 Docker Hub에 게시하지 않습니다. 해당 주소에는 여전히 이전 업스트림 버전이 있습니다 | `ghcr.io/isdoge/fast-note-sync-service` |
| Tencent `cnb.cool` 이미지 저장소 및 다운로드 소스 | cnb에 더 이상 동기화하지 않습니다. 원클릭 스크립트의 `--cnb` 옵션과 이미지 전환 메뉴, 관리 패널의 cnb 항목도 함께 제거되었습니다 | GitHub |
| 페이니우 fnOS `.fpk` 설치 패키지 | 더 이상 빌드하지 않습니다 | Docker 또는 바이너리 배포 |
| Git 동기화의 `ssh://`, `git://`, `user@host:path` 저장소 주소 | 이러한 형식은 이전부터 동기화가 실제로 불가능했으며, 이제 저장 및 검증 시 명확히 안내합니다 | `http` / `https` 주소 |

### 업스트림 버전에서 업그레이드

- 먼저 데이터 디렉터리와 구성을 **백업**하세요. v3.7.0 첫 실행 시 일회성 데이터 마이그레이션 3건(태그 인덱스 백필, 노트 크기 백필, 초 단위 타임스탬프 → 밀리초 변환)이 실행됩니다. v3.8.0도 첫 실행 시 경로 정규화 마이그레이션을 한 번 수행하여 기존 데이터에서 백슬래시가 포함된 경로를 슬래시로 변경합니다. 대상 경로가 이미 사용 중이면 백슬래시가 포함된 항목의 이름을 `*.conflict.<타임스탬프>.*`로 변경하여 보존하며, 덮어쓰거나 삭제하지 않습니다. 기존 MySQL / MariaDB 배포 환경에서 v3.8.0으로 업그레이드하면 첫 실행 시 경로와 보관소 이름 열이 대소문자를 구분하는 바이너리 타입(`varbinary(1024)` / `varbinary(255)`)으로 변경되며, 변경 전에 바이트 길이 사전 검사가 자동으로 실행됩니다. 기존 데이터에 1024 UTF-8 바이트를 초과하는 긴 경로(또는 255바이트를 초과하는 보관소 이름)가 있으면 사전 검사가 구체적인 테이블 이름과 레코드 ID를 안내하고 마이그레이션을 중단하므로, 길이를 줄인 뒤 다시 시작하면 됩니다.
- **Docker 배포**: 이미지 주소를 `ghcr.io/isdoge/fast-note-sync-service:latest`로 변경하세요. 볼륨과 구성은 그대로 두어도 됩니다.
- **v3.8.4 첫 실행** 시 기존의 모든 노트, 첨부 파일, 구성, 폴더 행에 128비트 임의 `revision` 토큰이 백필됩니다(SQLite, PostgreSQL, MySQL / MariaDB 모두 해당). 수동 작업은 필요 없지만, 첫 실행에서 각 행을 한 번씩 기록하므로 데이터가 많은 환경에서는 먼저 데이터베이스를 백업하세요.
- **바이너리 배포**: 이 저장소의 Releases에서 해당 플랫폼의 패키지를 내려받아 프로그램을 교체하거나, 아래의 원클릭 스크립트를 다시 실행하세요.
- **동작 변화**(발췌, 전체 내용은 업데이트 로그의 '변경' 및 '보안' 섹션 참조):
  - `trusted-proxies`는 기본적으로 루프백 주소만 신뢰합니다. 동일 호스트 Docker + Nginx 배포에서 토큰을 IP에 바인딩한 경우, 게이트웨이 주소를 `trusted-proxies`에 추가해야 합니다.
  - 노트 보관소가 제한된 API 토큰은 요청에 반드시 보관소 매개변수를 포함해야 합니다.
  - Git 동기화 저장소가 사설망 또는 `100.64.0.0/10`(예: Tailscale로 접근하는 Gitea)에 있는 경우, 주소 또는 대역을 `git.allowed-private-hosts`에 추가해야 합니다.
  - 응답이 전혀 없는 WebSocket 연결은 약 100초 후에 끊깁니다(이전에는 약 75초). Cloudflare Tunnel 등의 경로에서 잦은 연결 끊김이 발생하면 `app.ws-ping-wait`를 늘리세요.
  - v3.8.9부터는 기본적으로 시스템 정크 파일(`.DS_Store`, `Thumbs.db`, `desktop.ini`, `._`로 시작하는 파일)을 받지 않습니다. 클라이언트가 이런 파일을 업로드하면 오류 코드 444가 반환됩니다. 보관소에 이미 있는 파일은 영향을 받지 않으며 계속 삭제할 수 있습니다. 평소처럼 동기화하려면 `app.sync-exclude-system-junk`를 `false`로 설정하세요.

## 🎯 주요 기능

* **🧰 MCP (Model Context Protocol) 기본 지원**:
  * `FNS`는 MCP 서버로써 `Cherry Studio`, `Cursor` 등 호환되는 AI 클라이언트에 연결될 수 있어, AI가 개인 노트와 첨부 파일을 읽고 쓸 수 있도록 지원하며 모든 변경 사항은 실시간으로 모든 단말기에 동기화됩니다.
  * 지식 조회 도구 7종 추가: 전문 검색, 깨진 링크, 고립 노트, 태그, 최근 수정, 접두사별 목록, 보관소 통계. `note_list`, `file_list` 페이지네이션 지원.
  * OpenAI Secure MCP Tunnel을 통해 ChatGPT 커넥터로 연결할 수 있습니다.
  * 쓰기와 삭제는 조건부 커밋을 지원합니다: 읽을 때 받은 `revision`을 함께 보내면, 다른 사람이 내용을 변경한 경우 덮어쓰지 않고 거부됩니다. 또한 노트 이력 보기 / 복원과 폴더 목록 도구를 추가했습니다.
  * 관리자는「시스템 설정 → 확장 → MCP 서비스」에서 언제든 MCP 엔드포인트를 켜거나 끌 수 있습니다(`server.mcp-enabled`에 해당하며 저장 후 재시작 없이 즉시 적용됩니다).
* **🚀 REST API 지원**:
  * 표준 REST API 인터페이스를 제공하여 프로그램 방식(예: 자동화 스크립트, AI 비서 통합)을 통한 Obsidian 노트의 CRUD 작업을 지원합니다.
  * 자세한 내용은 [RESTful API 문서](/docs/REST_API.md) 또는 [OpenAPI 문서](/docs/swagger.yaml)를 참조하세요.
  * 노트와 첨부 파일의 쓰기, 삭제는 조건부 커밋(`baseRevision` / `baseHash`)을 지원하여 동시 수정 덮어쓰기를 방지합니다.
  * 토큰은 자신의 실제 권한을 조회할 수 있습니다(`GET /api/user/token-capabilities`). 클라이언트가 '왜 쓸 수 없는지'를 진단하는 데 유용합니다.
* **📁 내장 로컬 디렉터리 동기화 및 CLI**:
  * 서버의 일반 폴더에 기존 디렉터리 구조 그대로 노트 보관소를 동기화하여, 같은 호스트의 스크립트·도구·블로그 생성기가 별도 동기화 클라이언트 없이 직접 읽고 쓸 수 있습니다. 기본값은 비활성화이며, 먼저 `config.yaml`의 `native-directory.allowed-roots`에 허용 폴더를 지정하고(Docker 배포 시 호스트 폴더 마운트 필요)「시스템 설정 → 확장 → 로컬 디렉터리 / CLI」에서 활성화하세요.
  * "읽기 전용 내보내기"와 "양방향 동기화"를 지원합니다. 양쪽에서 동시에 수정된 파일은 수정 시각으로 덮어쓰지 않고 충돌로 기록해 직접 선택할 수 있으며, 마운트 확인과 대량 삭제 보호가 내장되어 매핑 등록을 삭제해도 디스크의 파일은 지워지지 않습니다.
  * `native-dir` 하위 명령을 내장하여 매핑과 충돌을 관리하거나, HTTP API를 통해 경로 기준으로 단일 노트 읽기/쓰기 및 첨부 파일 업로드/다운로드를 수행할 수 있습니다(디렉터리 동기화 활성화나 폴더 마운트 불필요).
  * 기존 `FastNodeSync-CLI` 마이그레이션 안내와 온라인 클라이언트 감지를 제공합니다. 자세한 내용은 [내장 로컬 디렉터리 및 CLI 문서(중국어)](/docs/native-directory.md)를 참조하세요.
* **💻 웹 관리 패널**:
  * 현대적인 관리 인터페이스가 내장되어 사용자 생성, 플러그인 구성 생성, 저장소 및 노트 콘텐츠 관리를 쉽게 처리할 수 있으며, 보관소 카드에서 노트와 첨부 파일의 사용 공간 비율을 구분 막대(GB/TB 및 좁은 화면 대응)로 표시합니다.
  * 동기화 로그에서 키워드·기기 이름 검색, 입력기 보호 초기화 및 일치 개수 표시를 지원하고, 노트 기록 창에 전용 기기 이름 열을 추가했습니다.
  * 만료된 로그인 토큰을 매일 자동으로 정리합니다.
* **🔄 멀티 디바이스 노트 동기화**:
  * Vault (저장소) 자동 생성을 지원합니다.
  * 노트 관리(CRUD)를 지원하며, 변경 사항은 밀리초 단위로 실시간으로 모든 온라인 디바이스에 배포됩니다.
  * 시스템 정크 파일(`.DS_Store`, `Thumbs.db`, `desktop.ini`, `._`로 시작하는 파일)은 기본적으로 받지 않습니다. `app.sync-exclude-system-junk`를 `false`로 설정하면 끌 수 있습니다.
* **🖼️ 첨부 파일 동기화 지원**:
  * 이미지 등 노트 이외 파일의 동기화를 완벽하게 지원합니다.
  * 대용량 첨부 파일의 분할 업로드 및 다운로드를 지원하며, 분할 크기를 구성하여 동기화 효율성을 높일 수 있습니다.
* **⚙️ 구성 동기화**:
  * `.obsidian` 구성 파일 동기화와 함께 구성 기록 조회 및 원클릭 롤백을 지원합니다.
  * `PDF` 읽기 진행 상태 동기화를 지원합니다.
* **📝 노트 이력**:
  * 웹 페이지 또는 플러그인 클라이언트 측에서 각 노트의 수정 이력 버전을 확인할 수 있습니다.
  * (서버 v1.2+ 필요)
* **🗑️ 휴지통**:
  * 노트 삭제 후 자동으로 휴지통으로 이동합니다.
  * 휴지통에서 노트를 복구할 수 있습니다. (첨부 파일 복구 기능은 향후 순차적으로 추가될 예정입니다.)

* **🚫 오프라인 동기화 전략**:
  * 노트 오프라인 편집 시 자동 병합을 지원합니다. (플러그인 설정 필요)
  * 오프라인에서 삭제한 경우 재연결 후 자동으로 보완되거나 동기화 삭제됩니다. (플러그인 설정 필요)

* **🔗 공유 기능**:
  * 노트 공유를 생성하거나 취소할 수 있습니다.
  * 공유된 노트에서 인용된 이미지, 오디오, 비디오 등의 첨부 파일을 자동으로 분석합니다.
  * 공유 방문 통계 기능을 제공합니다.
  * 공유 노트의 액세스 비밀번호를 설정할 수 있습니다.
  * 공유 노트에 대한 단축 링크를 생성할 수 있습니다.
  * 공유 링크에 사용하는 공개 주소는 재시작 없이 실행 중에 업데이트할 수 있습니다(공개 주소가 바뀌는 환경에 적합).
* **📂 폴더 동기화**:
  * 폴더의 생성/이름 변경/이동/삭제 동기화를 지원합니다.

* **🌳 Git 자동화**:
  * 첨부 파일 및 노트에 변경이 발생하면 자동으로 업데이트되어 원격 Git 저장소로 푸시됩니다.
  * 저장소 주소는 http / https를 지원합니다. 사설망 저장소는 `git.allowed-private-hosts` 화이트리스트에 추가해야 합니다.
  * 작업 종료 후 시스템 메모리를 자동으로 해제합니다.
  * 하위 디렉터리 샌드박스와 정적 블로그 게시(Astro / Firefly)를 지원합니다: 지정한 원본 디렉터리만 저장소의 대상 하위 디렉터리로 내보내고, frontmatter로 필터링하며, 내보내기 전에 글을 검증하고, 참조 이미지를 `./assets/`로 모은 뒤 실제 푸시 후 배포 Webhook을 호출합니다.

* **☁️ 멀티 스토리지 백업 및 단방향 미러 동기화**:
  * S3/OSS/R2/WebDAV/로컬 등 다양한 스토리지 프로토콜을 지원합니다.
  * 전체/증분 ZIP 정기 아카이브 백업을 지원합니다.
  * Vault 리소스의 원격 스토리지 단방향 미러 동기화를 지원합니다.
  * 만료된 백업을 자동으로 정리하고 맞춤 보존 기간을 지원합니다.

* **🛡️ 동기화 안전 검증 및 운영 강화**:
  * 경로 그룹별 읽기 전용 미러 목록과 디렉터리 버전 조건 보호를 제공하여 최신 플러그인의 단방향 미러링·변경 미리보기·부분 캐시 복구를 지원합니다.
  * 첨부 파일 분할 다운로드 시 버전을 고정하여 다운로드 도중 파일이 바뀌면 혼합을 거부하고 다시 받도록 안내합니다(구버전 클라이언트 영향 없음).
  * 전체 동기화 라운드 완료 보고를 지원하며, 온라인 기기 API에 최근 활동 시각과 최근 동기화 성공 시각을 추가했습니다.
  * 상태 점검에서 비정상 종료 후 무결성 위험 및 컨테이너 리소스 제한 힌트를 제공하며, 컨테이너 엔트리포인트가 종료 신호를 올바르게 전달해 안전하게 종료합니다.
  * 최신 플러그인(v2.7.8+)의 대용량 첨부 파일 충돌 명시적 덮어쓰기, 고동시성 증분 읽기 및 대용량 ZIP 백업 일관성 개선, 백업이 필수인 `cleanup-legacy-settings` 정리 명령, 휴지통·동기화 로그·기록 보존 기간의 독립 적용을 지원합니다.

* **🗄️ 멀티 데이터베이스 지원**:
  * SQLite, PostgreSQL, MySQL / MariaDB(MySQL 8.4, MariaDB 11.4에서 검증됨)를 지원하여 개인부터 팀까지 다양한 배포 요구 사항을 충족합니다. 노트 등 사용자 데이터를 PostgreSQL 또는 MySQL / MariaDB에 저장하려면 `user-database.type`과 연결 매개변수도 명시적으로 설정해야 합니다(비워 두면 기본적으로 로컬 SQLite 파일에 기록되며, MySQL / MariaDB 계정에는 `CREATE DATABASE` 권한이 필요합니다).

## ☕ 후원 및 지원

- 이 프로젝트는 HaierKeys가 만들었습니다. 도움이 되었다면 아래의 방법으로 원작자를 후원할 수 있습니다(후원금은 원작자에게 전달되며, 이 저장소의 유지 관리와는 무관합니다):

  | Ko-fi *중국 외 지역*                                                                             |    | WeChat Pay *중국 국내 지역*                    |
  |--------------------------------------------------------------------------------------------------|----|------------------------------------------------|
  | [<img src="/docs/images/kofi.png" alt="BuyMeACoffee" height="150">](https://ko-fi.com/haierkeys) | 또는 | <img src="/docs/images/wxds.png" height="150"> |

  - 후원자 명단:
    - <a href="https://github.com/isdoge/fast-note-sync-service/blob/master/docs/Support.ko.md">Support.ko.md</a>

## ⏱️ 업데이트 로그

- ♨️ [업데이트 로그 보기](/docs/CHANGELOG.ko.md)

## 🗺️ 로드맵 (Roadmap)

- [x] WebSocket `Protobuf` 전송 형식 지원을 추가하여 동기화 전송 효율을 강화합니다.
- [x] 기존 권한 부여 메커니즘을 격리 및 최적화하여 전반적인 보안을 향상합니다.
- [x] Web UI에서 노트 실시간 업데이트를 추가합니다.
- [ ] 클라이언트 간 P2P 메시지 전송을 추가합니다 (노트 및 첨부 파일 제외, LocalSend와 유사한 기능, 클라이언트 측 저장은 지원되지 않으나 서버 측 저장은 가능).
- [x] 다양한 도움말 문서 보완.
- [ ] 더 많은 인트라넷 통과(릴레이 게이트웨이) 지원.
- [x] 빠른 배포 계획:
  * 서버 주소(공용 IP)와 계정 자격 증명만 제공하면 FNS 서버 측 배포가 완료됩니다.
- [x] 기존의 오프라인 노트 병합 방안을 최적화하고 충돌 처리 메커니즘을 추가합니다.

로드맵은 원작자의 계획을 그대로 따릅니다. 독립 유지 관리 버전은 이 목록을 항목별로 진행하며, 완료하는 대로 하나씩 체크합니다.

> **개선 제안이나 새로운 아이디어가 있으시면 언제든지 issue를 제출하여 공유해 주세요. 적절한 제안은 신중히 평가하여 채택할 것입니다.**

## 🚀 빠른 배포

다양한 설치 방법을 제공합니다. **원클릭 스크립트** 또는 **Docker**를 사용하는 것을 권장합니다.

### 방법 1: 원클릭 스크립트 (권장)

시스템 환경을 자동으로 감지하고 설치 및 서비스 등록을 완료합니다.

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/isdoge/fast-note-sync-service/master/scripts/quest_install.sh)
```


**스크립트의 주요 동작:**

  * 현재 시스템에 적합한 Release 바이너리 파일을 자동으로 다운로드합니다.
  * 기본적으로 `/opt/fast-note`에 설치되며, `/usr/local/bin/fns`에 글로벌 바로 가기 명령 `fns`를 생성합니다.
  * Systemd (Linux) 또는 Launchd (macOS) 서비스를 구성하고 시작하여 자동 실행을 사용 설정합니다.
  * **대화형 메뉴**: `fns`를 직접 실행하면 설치/업그레이드, 서비스 제어, 자동 실행 설정을 할 수 있는 대화형 메뉴가 열립니다.
  * **관리 명령**: `fns [install|uninstall|start|stop|status|update|menu]`

-----

### 방법 2: Docker 배포

이미지는 GitHub Container Registry에 게시되며 linux/amd64, linux/arm64, linux/arm/v7을 지원합니다. Docker Hub의 `haierkeys/fast-note-sync-service`는 이전 업스트림 버전이므로 섞어 사용하지 마세요.

#### Docker Run

```bash
# 1. 이미지 풀
docker pull ghcr.io/isdoge/fast-note-sync-service:latest

# 2. 컨테이너 시작
docker run -tid --name fast-note-sync-service \
    -p 9000:9000 \
    -v /data/fast-note-sync/storage/:/fast-note-sync/storage/ \
    -v /data/fast-note-sync/config/:/fast-note-sync/config/ \
    ghcr.io/isdoge/fast-note-sync-service:latest
```

#### Docker Compose

docker-compose.yaml 파일 생성:

```yaml
version: '3'
services:
  fast-note-sync-service:
    image: ghcr.io/isdoge/fast-note-sync-service:latest
    container_name: fast-note-sync-service
    restart: always
    ports:
      - "9000:9000"  # RESTful API 및 WebSocket 포트 (/api/user/sync는 WebSocket 인터페이스 주소)
    volumes:
      - ./storage:/fast-note-sync/storage  # 데이터 저장소
      - ./config:/fast-note-sync/config    # 구성 파일
```

서비스 시작:

```bash
docker compose up -d
```

-----

### 방법 3: 수동 바이너리 설치

[Releases](https://github.com/isdoge/fast-note-sync-service/releases)에서 해당 시스템용 최신 버전을 다운로드하고 압축을 푼 후 실행합니다:

```bash
./fast-note-sync-service run -c config/config.yaml
```

### 방법 4: 원격 배포 스크립트

로컬에서 `scripts/remote_deploy.sh`를 실행하고 서버 주소와 SSH 계정을 제공하면 원격 Linux 서버에 배포할 수 있습니다. 바이너리 + systemd와 Docker Compose 두 가지 방식을 지원하며, 자세한 내용은 [원격 배포 문서](/docs/runbook/remote-deploy.en.md)를 참조하세요.

```bash
./scripts/remote_deploy.sh 203.0.113.10 -u root
```

## 📖 사용 가이드

1.  **관리 패널 액세스**:
    브라우저에서 `http://{서버 IP}:9000`을 엽니다.
2.  **초기 설정**:
    최초 방문 시 계정을 등록해야 합니다. *(등록 기능을 비활성화하려면 구성 파일에서 `user.register-is-enable: false`로 설정하세요)*
3.  **클라이언트 구성**:
    관리 패널에 로그인하고 **"API 구성 복사"**를 클릭합니다.
4.  **Obsidian에 연결**:
    Obsidian 플러그인 설정 페이지를 열고 방금 복사한 구성 정보를 붙여넣습니다.


## ⚙️ 구성 설명

기본 구성 파일은 `config.yaml`입니다. 프로그램은 **루트 디렉터리** 또는 **config/** 디렉터리에서 자동으로 검색합니다.

전체 구성 예 보기: [config/config.yaml](https://github.com/isdoge/fast-note-sync-service/blob/master/config/config.yaml)

추가 문서:
- [구성 항목 참조](/docs/runbook/configuration.en.md)
- [리버스 프록시 및 사설망 액세스](/docs/runbook/reverse-proxy.en.md)
- [업그레이드 가이드](/docs/runbook/upgrade.en.md)
- [문제 해결 및 오류 코드](/docs/runbook/troubleshooting.en.md)
- [원격 배포](/docs/runbook/remote-deploy.en.md)
- [Firefly 블로그 게시(루프백 Git 게이트웨이, 영어)](/docs/runbook/firefly-blog.en.md)
- [내장 로컬 디렉터리 및 CLI(중국어)](/docs/native-directory.md)

## 🌐 Nginx 역방향 프록시 예

전체 구성 예 보기: [https-nginx-example.conf](https://github.com/isdoge/fast-note-sync-service/blob/master/scripts/https-nginx-example.conf)

## 🧰 MCP (Model Context Protocol) 지원

FNS는 현재 **MCP (Model Context Protocol)**를 기본 지원하며, **SSE** 및 **StreamableHTTP** 두 가지 전송 프로토콜을 모두 제공합니다.

FNS를 MCP 서버로 Cherry Studio, Cursor, Claude Code, hermes-agent 등 호환되는 AI 클라이언트에 직접 연결할 수 있습니다. 연결 후 AI는 개인 노트와 첨부 파일을 읽고 쓸 수 있는 권한을 얻게 됩니다. 또한 MCP를 통한 변경 사항은 WebSocket을 통해 실시간으로 각 클라이언트 디바이스에 동기화됩니다.

MCP를 일시적으로 중지하려면 관리자가 WebGUI「시스템 설정 → 확장 → MCP 서비스」에서 스위치를 전환하면 되며(`server.mcp-enabled`에 해당), 저장 후 재시작 없이 바로 적용됩니다.

### 공통 요청 헤더 매개변수

어떤 전송 모드를 사용하든 상관없이 다음 요청 헤더가 지원됩니다:

- **Authorization Header**: `Authorization: Bearer <사용자 API 토큰>` (WebGUI의 API 구성 복사 옵션에서 가져옴)
- **선택적 Header**: `X-Default-Vault-Name: <노트 보관소 이름>` (도구 호출 시 `vault` 매개변수가 제공되지 않은 경우 MCP 작업의 기본 보관소를 지정)
- **선택적 Header**: `X-Client: <클라이언트 유형>` (MCP에 연결하는 클라이언트 유형, 예: `Cherry Studio`, `OpenClaw`)
- **선택적 Header**: `X-Client-Version: <클라이언트 버전>` (연결하는 클라이언트의 버전, 예: `1.1`)
- **선택적 Header**: `X-Client-Name: <클라이언트 이름>` (연결하는 클라이언트의 이름, 예: `Mac`)

---

### 연결 구성: StreamableHTTP 모드 (권장)

StreamableHTTP는 MCP 에코시스템의 표준 전송 프로토콜입니다. 단일 엔드포인트로 요청을 완료할 수 있어 방화벽 친화적이며 새로운 MCP 클라이언트(예: Claude Code 및 hermes-agent)에서 기본 지원됩니다.

- **인터페이스 주소**: `http://<서버 IP 또는 도메인>:<포트>/api/mcp`
- **요청 메서드**: `POST` (요청/알림 전송), `GET` (서버 푸시 감시), `DELETE` (세션 종료)

#### 예: Claude Code / hermes-agent / Cursor 등

*(참고: `<ServerIP>`, `<Port>`, `<Token>`, `<VaultName>`을 실제 정보로 교체해 주세요)*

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

### 연결 구성: SSE 모드 (하위 호환)

SSE 모드는 레거시 전송 프로토콜입니다. 하위 호환성을 유지하기 위해 완전히 보존되었으며 SSE만 지원하는 MCP 클라이언트(예: Cherry Studio)에 적합합니다.

- **인터페이스 주소**: `http://<서버 IP 또는 도메인>:<포트>/api/mcp/sse`

#### 예: Cherry Studio / Cline 등

*(참고: `<ServerIP>`, `<Port>`, `<Token>`, `<VaultName>`을 실제 정보로 교체해 주세요)*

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

## 🔗 클라이언트 & 클라이언트 플러그인 & 협력 프로젝트

* Obsidian Fast Note Sync 플러그인
  * [Obsidian Fast Note Sync 플러그인](https://github.com/isdoge/obsidian-fast-note-sync)
* 제3자 클라이언트
  * [FastNodeSync-CLI](https://github.com/Go1c/FastNodeSync-CLI) FNS WebSocket 동기화 프로토콜을 기반으로 Python으로 구현된 실시간 양방향 동기화 명령줄 클라이언트입니다. GUI가 없는 Linux 서버 환경(예: OpenClaw)에 적합하며 Obsidian 데스크톱/모바일 앱과 동등한 동기화 성능을 제공합니다.
  * [go-fast-note-sync](https://github.com/erichll/go-fast-note-sync) FNS WebSocket 동기화 프로토콜을 기반으로 Go로 개발된 Go CLI 백그라운드 동기화 데몬입니다. 주로 Linux 헤드리스 환경을 대상으로 하며 macOS 및 Windows도 지원합니다.
  * [Fast-note-sync-docker](https://github.com/youpingfang/obsidian-note-sync-docker) Docker, Python, FNS WebSocket 동기화 프로토콜을 활용한 빠른 컨테이너화 배포 솔루션으로 노트 저장소와 구성 파일을 원격 서버에 동기화합니다.
* 협력 프로젝트
  * [Share to Save](https://github.com/chenxiccc/Obsidian-Share-to-Save) 공유된 웹페이지 URL을 자동으로 마크다운 노트로 다운로드하는 Obsidian 플러그인입니다.
