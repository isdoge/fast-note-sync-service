// Package app provides application container, encapsulates all dependencies and services
// Package app 提供应用容器，封装所有依赖和服务
package app

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/fileurl"
	"github.com/haierkeys/fast-note-sync-service/pkg/workerpool"
	"github.com/haierkeys/fast-note-sync-service/pkg/writequeue"
	"golang.org/x/mod/semver"

	"github.com/gin-gonic/gin/binding"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// App application container, encapsulates all dependencies and services
// App 应用容器，封装所有依赖和服务
type App struct {
	// Embedded sub-containers
	*Infra
	*Repositories
	*Services

	// App-level state and control
	shutdownCh      chan struct{}
	UpgradeSignal   chan string
	StartTime       time.Time
	wg              sync.WaitGroup
	checkVersionMu  sync.RWMutex
	checkVersion    pkgapp.CheckVersionInfo
	serviceReleases []pkgapp.HistoricalVersion // Cached filtered service releases // 缓存的已过滤服务版本列表
	pluginReleases  []pkgapp.HistoricalVersion // Cached filtered plugin releases // 缓存的已过滤插件版本列表
	// configMu guards the config reload bookkeeping below. Fingerprints are taken
	// when the server starts and refreshed only when a hot-reloadable field is
	// applied, so the file watcher can tell "restart required" from "apply in place".
	// configMu 保护下面的配置重载簿记。指纹在服务启动时记录，只有应用热更新字段时刷新，
	// 文件监听器据此区分“需要重启”和“原地更新”。
	configMu             sync.Mutex
	configHotFingerprint string // Fingerprint of the running config, admin-uid normalized away // 运行中配置的指纹（已归一化 admin-uid）
	supportRecordsMu     sync.RWMutex
	supportRecords       map[string][]pkgapp.SupportRecord
	wss                  *pkgapp.WebsocketServer // WebSocket server reference // WebSocket 服务器引用
	// shareBaseURL is the runtime share base URL override set through the admin
	// API; empty means the configured server.share-base-url applies.
	// shareBaseURL 是管理接口设置的运行时分享基址覆盖值；为空时沿用配置的
	// server.share-base-url。
	shareBaseURL *ShareBaseURLStore
}

// NewApp creates application container instance
// NewApp 创建应用容器实例
// Initializes all dependencies and performs dependency injection
// 初始化所有依赖并进行依赖注入
// cfg: application configuration (required)
// cfg: 应用配置（必须）
// logger: zap logger (required)
// logger: zap 日志器（必须）
// db: database connection (required)
// db: 数据库连接（必须）
// efs: frontend files embedded file system
// efs: 前端文件嵌入文件系统
func NewApp(cfg *AppConfig, logger *zap.Logger, db *gorm.DB, efs embed.FS) (*App, error) {
	if cfg == nil || logger == nil || db == nil {
		return nil, fmt.Errorf("config, logger and db are required")
	}

	// 1. Initialize Infrastructure
	infra, err := initInfra(cfg, logger, db)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize infra: %w", err)
	}

	// 1.5 Resolve stable token signing seed before any token is issued or parsed
	// 1.5 在签发或校验任何令牌之前解析稳定的令牌签名种子
	a0 := &App{Infra: infra}
	a0.resolveTokenSigningSeed()

	// 2. Initialize Repositories
	repos := initRepositories(infra.Dao)

	// 3. Initialize App shell
	a := &App{
		Infra:         infra,
		Repositories:  repos,
		shutdownCh:    make(chan struct{}),
		UpgradeSignal: make(chan string, 1),
		StartTime:     time.Now(),
	}

	// 4. Initialize Services (needs app context for some reason? No, it's just wiring)
	a.Services = initServices(cfg, infra, repos, logger)
	if a.Services != nil && a.HealthService != nil {
		if err := a.HealthService.Start(); err != nil {
			logger.Warn("failed to initialize integrity health marker", zap.Error(err))
		}
	}

	// Record the startup config fingerprint so the config-file watcher can decide
	// later whether a change needs a full server rebuild or can be applied in place.
	// 记录启动时的配置指纹，供配置文件监听器后续判断是整体重建服务还是原地热更新。
	if err := a.captureConfigFingerprint(cfg); err != nil {
		return nil, fmt.Errorf("failed to fingerprint startup config: %w", err)
	}

	// Load support records
	a.loadSupportRecords(efs)

	// Restore a runtime share base URL override persisted by a previous run, so
	// a CGNAT / tunnel address survives restarts without editing the config.
	// 恢复上一次运行持久化的分享基址覆盖值，让 CGNAT / 内网穿透地址在重启后
	// 继续生效，无需改配置。
	a.shareBaseURL = NewShareBaseURLStore(defaultShareBaseURLStorePath())
	if err := a.shareBaseURL.Load(); err != nil {
		logger.Warn("failed to load runtime share base url override; using configured value", zap.Error(err))
	}

	logger.Info("App container initialized successfully")
	return a, nil
}

// Close releases resources held by application container
// Close 释放应用容器持有的资源
func (a *App) Close() error {
	if a.Dao != nil && a.Dao.BleveMgr != nil {
		if err := a.Dao.BleveMgr.CloseAll(); err != nil {
			a.logger.Error("failed to close all Bleve indexes", zap.Error(err))
		} else {
			a.logger.Info("All Bleve indexes closed")
		}
	}

	if a.DB != nil {
		sqlDB, err := a.DB.DB()
		if err != nil {
			return fmt.Errorf("failed to get sql.DB: %w", err)
		}
		if err := sqlDB.Close(); err != nil {
			return fmt.Errorf("failed to close database: %w", err)
		}
		a.logger.Info("Database connection closed")
	}
	return nil
}

// Config gets application configuration
// Config 获取应用配置
func (a *App) Config() *AppConfig {
	return a.config
}

// captureConfigFingerprint stores fingerprints of the config as it is bound into
// the running server. Called once at startup and after each in-place hot reload.
// captureConfigFingerprint 记录当前绑定到运行中服务的配置指纹；启动时调用一次，
// 之后每次原地热更新再刷新。
func (a *App) captureConfigFingerprint(cfg *AppConfig) error {
	hot, err := ConfigFingerprint(cfg, true)
	if err != nil {
		return err
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	a.configHotFingerprint = hot
	return nil
}

// ApplyConfigFileReload handles a config-file write detected by the watcher.
// It returns true when settings bound at initialization changed and the caller
// must rebuild the server. A change confined to user.admin-uid is applied to the
// live in-memory config and returns false, so updating the administrator no
// longer tears down listeners or resets in-flight connections.
// ApplyConfigFileReload 处理监听器检测到的配置文件写入。
// 返回 true 表示初始化时绑定的设置发生变化，调用方必须重建服务；
// 若变化仅限 user.admin-uid，则直接更新内存配置并返回 false，
// 避免设置管理员时关闭监听器、打断正在进行的连接。
func (a *App) ApplyConfigFileReload(next *AppConfig) bool {
	if a == nil || a.config == nil || next == nil {
		return true
	}
	hot, err := ConfigFingerprint(next, true)
	if err != nil {
		a.logger.Error("config reload failed to fingerprint new config", zap.Error(err))
		return true
	}

	a.configMu.Lock()
	if hot != a.configHotFingerprint {
		a.configMu.Unlock()
		return true
	}

	previousAdminUID := a.config.User.AdminUID
	a.config.User.AdminUID = next.User.AdminUID
	previousNativeDirEnabled := a.config.NativeDirectory.EnabledValue()
	nextNativeDirEnabled := next.NativeDirectory.EnabledValue()
	nextEnabledCopy := nextNativeDirEnabled
	a.config.NativeDirectory.Enabled = &nextEnabledCopy
	previousMCPEnabled := a.config.Server.MCPEnabledValue()
	nextMCPEnabled := next.Server.MCPEnabledValue()
	nextMCPEnabledCopy := nextMCPEnabled
	a.config.Server.MCPEnabled = &nextMCPEnabledCopy
	previousContainerUpgrade := a.config.App.ContainerInPlaceUpgradeEnabled()
	nextContainerUpgrade := next.App.ContainerInPlaceUpgradeEnabled()
	nextContainerUpgradeCopy := nextContainerUpgrade
	a.config.App.ContainerInPlaceUpgrade = &nextContainerUpgradeCopy
	a.configHotFingerprint = hot
	a.configMu.Unlock()

	if previousAdminUID != next.User.AdminUID {
		a.logger.Info("config reload applied without restart",
			zap.String("field", "user.admin-uid"),
			zap.Int("value", next.User.AdminUID))
	}
	if previousNativeDirEnabled != nextNativeDirEnabled {
		a.logger.Info("config reload applied without restart",
			zap.String("field", "native-directory.enabled"),
			zap.Bool("value", nextNativeDirEnabled))
		if a.Services != nil && a.NativeDirectoryService != nil {
			if err := a.NativeDirectoryService.SyncGlobalRuntime(context.Background()); err != nil {
				a.logger.Warn("native directory: sync global runtime on reload failed", zap.Error(err))
			}
		}
	}
	if previousMCPEnabled != nextMCPEnabled {
		a.logger.Info("config reload applied without restart",
			zap.String("field", "server.mcp-enabled"),
			zap.Bool("value", nextMCPEnabled))
	}
	if previousContainerUpgrade != nextContainerUpgrade {
		a.logger.Info("config reload applied without restart",
			zap.String("field", "app.container-in-place-upgrade"),
			zap.Bool("value", nextContainerUpgrade))
	}
	return false
}

// IsContainerInPlaceUpgradeEnabled reports whether in-place upgrade inside a container is enabled.
// IsContainerInPlaceUpgradeEnabled 返回容器内原地升级当前是否处于允许状态。
func (a *App) IsContainerInPlaceUpgradeEnabled() bool {
	if a == nil || a.config == nil {
		return true
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	return a.config.App.ContainerInPlaceUpgradeEnabled()
}

// IsMCPEnabled reports whether the MCP service endpoints are currently enabled.
// IsMCPEnabled 返回 MCP 服务端点当前是否处于启用状态。
func (a *App) IsMCPEnabled() bool {
	if a == nil || a.config == nil {
		return true
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	return a.config.Server.MCPEnabledValue()
}

// UpdateMCPConfig persists MCP runtime configuration changes and reports whether
// changing init-bound options requires a server rebuild/restart.
// UpdateMCPConfig 持久化 MCP 运行时配置变更，并报告是否改动了需要重建/重启服务的选项。
func (a *App) UpdateMCPConfig(enabled *bool, ssePingInterval *int, disableLocalhostProtection *bool) (bool, error) {
	if a == nil || a.config == nil {
		return false, fmt.Errorf("app config is nil")
	}

	a.configMu.Lock()
	defer a.configMu.Unlock()

	prevEnabled := a.config.Server.MCPEnabled
	prevPing := a.config.Server.MCPSSEPingInterval
	prevDisable := a.config.Server.MCPDisableLocalhostProtection

	if enabled != nil {
		v := *enabled
		a.config.Server.MCPEnabled = &v
	}
	if ssePingInterval != nil {
		a.config.Server.MCPSSEPingInterval = *ssePingInterval
	}
	if disableLocalhostProtection != nil {
		a.config.Server.MCPDisableLocalhostProtection = *disableLocalhostProtection
	}

	if err := a.config.Save(); err != nil {
		a.config.Server.MCPEnabled = prevEnabled
		a.config.Server.MCPSSEPingInterval = prevPing
		a.config.Server.MCPDisableLocalhostProtection = prevDisable
		return false, err
	}

	if a.configHotFingerprint != "" {
		hot, err := ConfigFingerprint(a.config, true)
		return err != nil || hot != a.configHotFingerprint, nil
	}
	return a.config.Server.MCPSSEPingInterval != prevPing ||
		a.config.Server.MCPDisableLocalhostProtection != prevDisable, nil
}

// Logger gets logger
// Logger 获取日志器
func (a *App) Logger() *zap.Logger {
	return a.logger
}

// SubmitTask submits task to Worker Pool
// SubmitTask 提交任务到 Worker Pool
// returns error if pool is full or closed
// 返回错误如果池已满或已关闭
func (a *App) SubmitTask(ctx context.Context, task func(context.Context) error) error {
	return a.workerPool.Submit(ctx, task)
}

// SubmitTaskAsync asynchronously submits task to Worker Pool (does not wait for results)
// SubmitTaskAsync 异步提交任务到 Worker Pool（不等待结果）
// returns error if pool is full or closed
// 返回错误如果池已满或已关闭
func (a *App) SubmitTaskAsync(ctx context.Context, task func(context.Context) error) error {
	return a.workerPool.SubmitAsync(ctx, task)
}

// Version gets version information
// Version 获取版本信息
func (a *App) Version() pkgapp.VersionInfo {
	return pkgapp.VersionInfo{
		Version:   Version,
		GitTag:    GitTag,
		BuildTime: BuildTime,
		Changelog: strings.ReplaceAll(Changelog, "@@@", "\n"),
	}
}

// CheckVersion gets version information
// CheckVersion 获取版本信息
func (a *App) CheckVersion(pluginVersion string) pkgapp.CheckVersionInfo {
	a.checkVersionMu.RLock()
	defer a.checkVersionMu.RUnlock()

	cv := a.checkVersion

	// Filter service history
	// 过滤服务端历史版本
	currentServiceVersion := a.Version().Version
	if !strings.HasPrefix(currentServiceVersion, "v") {
		currentServiceVersion = "v" + currentServiceVersion
	}
	latestServiceVersion := cv.VersionNewName
	if !strings.HasPrefix(latestServiceVersion, "v") {
		latestServiceVersion = "v" + latestServiceVersion
	}

	if semver.Compare(latestServiceVersion, currentServiceVersion) > 0 {
		cv.VersionHistory = make([]pkgapp.HistoricalVersion, 0)
		for i := 1; i < len(a.serviceReleases); i++ {
			vInfo := a.serviceReleases[i].Version
			if !strings.HasPrefix(vInfo, "v") {
				vInfo = "v" + vInfo
			}
			if semver.Compare(vInfo, currentServiceVersion) > 0 {
				hVal := a.serviceReleases[i]
				hVal.Version = strings.TrimPrefix(hVal.Version, "v")
				cv.VersionHistory = append(cv.VersionHistory, hVal)
			}
		}
	}

	// Compare plugin versions and filter history
	// 比较插件版本并过滤历史版本
	if pluginVersion != "" && cv.PluginVersionNewName != "" {
		v1 := pluginVersion
		if !strings.HasPrefix(v1, "v") {
			v1 = "v" + v1
		}
		v2 := cv.PluginVersionNewName
		if !strings.HasPrefix(v2, "v") {
			v2 = "v" + v2
		}
		cv.PluginVersionIsNew = semver.Compare(v2, v1) > 0

		if cv.PluginVersionIsNew {
			cv.PluginVersionHistory = make([]pkgapp.HistoricalVersion, 0)
			for i := 1; i < len(a.pluginReleases); i++ {
				vInfo := a.pluginReleases[i].Version
				if !strings.HasPrefix(vInfo, "v") {
					vInfo = "v" + vInfo
				}
				if semver.Compare(vInfo, v1) > 0 {
					hVal := a.pluginReleases[i]
					hVal.Version = strings.TrimPrefix(hVal.Version, "v")
					cv.PluginVersionHistory = append(cv.PluginVersionHistory, hVal)
				}
			}
		}
	}

	// Version number returned to client does not have v prefix
	// 返回给客户端的版本号不带 v 前缀
	cv.VersionNewName = strings.TrimPrefix(cv.VersionNewName, "v")
	cv.PluginVersionNewName = strings.TrimPrefix(cv.PluginVersionNewName, "v")
	cv.SyncUpChunkNum = a.config.App.SyncUpChunkNum
	cv.SyncDownChunkNum = a.config.App.SyncDownChunkNum
	cv.PipelineWindowUp = a.config.App.PipelineWindowUpClamped()
	cv.PipelineWindowDown = a.config.App.PipelineWindowDownClamped()
	// Returns the link information as-is from setting (already set by task)
	// 直接返回设置中的链接信息（已由任务设置）
	return cv
}

// SetCheckVersionInfo sets version check information
// SetCheckVersionInfo 设置版本检查信息
func (a *App) SetCheckVersionInfo(info pkgapp.CheckVersionInfo) {
	a.checkVersionMu.Lock()
	defer a.checkVersionMu.Unlock()
	a.checkVersion = info
}

// SetCheckVersionReleases sets all filtered service and plugin releases
// SetCheckVersionReleases 设置所有过滤后的服务和插件发布版本列表
func (a *App) SetCheckVersionReleases(serviceReleases, pluginReleases []pkgapp.HistoricalVersion) {
	a.checkVersionMu.Lock()
	defer a.checkVersionMu.Unlock()
	a.serviceReleases = serviceReleases
	a.pluginReleases = pluginReleases
}

// SetWSS sets WebSocket server reference and binds sync hooks
// SetWSS 设置 WebSocket 服务器引用并绑定同步钩子
func (a *App) SetWSS(wss *pkgapp.WebsocketServer) {
	a.wss = wss
	if a.wss != nil && a.Services != nil && a.Services.TokenService != nil {
		a.Services.TokenService.SetSyncHandler(func(uid int64, tokenID int64, scope string, kick bool) {
			if kick {
				a.wss.KickToken(uid, tokenID)
			} else {
				a.wss.UpdateTokenScope(uid, tokenID, scope)
			}
		})
	}
	if a.wss != nil && a.Services != nil && a.Services.NativeDirectoryService != nil {
		a.Services.NativeDirectoryService.SetBroadcaster(a.wss)
	}
}

// GetWSS gets WebSocket server reference
// GetWSS 获取 WebSocket 服务器引用
func (a *App) GetWSS() *pkgapp.WebsocketServer {
	return a.wss
}

// BroadcastClientInfo broadcasts version information to all connected clients
// BroadcastClientInfo 向所有连接的客户端广播版本信息
func (a *App) BroadcastClientInfo() {
	if a.wss != nil {
		a.wss.BroadcastClientInfo()
	}
}

// Validator gets validator
// Validator 获取验证器
func (a *App) Validator() pkgapp.ValidatorInterface {
	if binding.Validator == nil {
		return nil
	}
	if v, ok := binding.Validator.(pkgapp.ValidatorInterface); ok {
		return v
	}
	return nil
}

// IsReturnSuccess whether to return success response
// IsReturnSuccess 是否返回成功响应
func (a *App) IsReturnSuccess() bool {
	return a.config.App.IsReturnSussess
}

// GetAuthTokenKey gets Token key
// GetAuthTokenKey 获取 Token 密钥
func (a *App) GetAuthTokenKey() string {
	return a.config.Security.AuthTokenKey
}

// IsProductionMode whether it is production mode
// IsProductionMode 是否为生产模式
// Judge based on Production field in log configuration
// 根据日志配置中的 Production 字段判断
func (a *App) IsProductionMode() bool {
	return a.config.Log.Production
}

// SyncChunkNums returns the configured upload/download sync batch sizes, used for v2
// handshake negotiation (design §2.3).
// SyncChunkNums 返回配置的上传/下载同步分批大小，用于 v2 握手协商（设计 §2.3）。
func (a *App) SyncChunkNums() (up int, down int) {
	return a.config.App.SyncUpChunkNum, a.config.App.SyncDownChunkNum
}

// PipelineWindows returns the clamped upload/download pipeline window sizes for v2 handshake
// negotiation (design §2.3); read live off a.config so a runtime admin change (pipeline-window-up/
// down set to 0) takes effect on the next connection's auth response without a restart.
// PipelineWindows 返回用于 v2 握手协商（设计 §2.3）的、经过钳制的上下行流水线窗口大小；
// 实时读取 a.config，因此后台运行时改配置（pipeline-window-up/down 设为 0）无需重启即可在
// 下一个连接的 auth 响应中生效。
func (a *App) PipelineWindows() (up int, down int) {
	return a.config.App.PipelineWindowUpClamped(), a.config.App.PipelineWindowDownClamped()
}

// GetTokenService gets TokenService
// GetTokenService 获取 Token 服务
func (a *App) GetTokenService() any {
	return a.TokenService
}

// IsPullFromGitHub returns whether current source is GitHub
// IsPullFromGitHub 返回当前拉取源是否为 GitHub
func (a *App) IsPullFromGitHub() bool {
	return a.sourceSelector.IsGitHub()
}

// SourceSelector returns the underlying SourceSelector, exposing Probe/Snapshot
// for the version-probe API and webgui latency panel.
// SourceSelector 返回底层的 SourceSelector，供版本探测接口与前端测速面板使用。
func (a *App) SourceSelector() *fileurl.SourceSelector {
	return a.sourceSelector
}

// SetPullSourceMode updates the runtime source selection mode and invalidates
// the cached probe snapshot. Called after config hot-reload changes pull-source.
// SetPullSourceMode 更新运行时的选源模式并使缓存的探测快照失效，
// 在配置热重载修改 pull-source 后调用。
func (a *App) SetPullSourceMode(mode string) {
	a.sourceSelector.SetMode(mode)
}

// ExecuteWrite executes write operation (serialized through Write Queue)
// ExecuteWrite 执行写操作（通过 Write Queue 串行化）
// uid: user ID, used to determine write queue
// uid: 用户 ID，用于确定写队列
// fn: write operation function
// fn: 写操作函数
func (a *App) ExecuteWrite(ctx context.Context, uid int64, fn func() error) error {
	return a.writeQueueMgr.Execute(ctx, strconv.FormatInt(uid, 10), fn)
}

// WorkerPool gets Worker Pool (for advanced operations)
// WorkerPool 获取 Worker Pool（用于高级操作）
func (a *App) WorkerPool() *workerpool.Pool {
	return a.workerPool
}

// WriteQueueManager gets Write Queue Manager (for advanced operations)
// WriteQueueManager 获取 Write Queue Manager（用于高级操作）
func (a *App) WriteQueueManager() *writequeue.Manager {
	return a.writeQueueMgr
}

// GetNoteService gets NoteService, supports setting client info
// GetNoteService 获取 NoteService，支持设置客户端信息
func (a *App) GetNoteService(clientType, clientName, clientVersion string) service.NoteService {
	if clientType != "" || clientName != "" || clientVersion != "" {
		return a.NoteService.WithClient(clientType, clientName, clientVersion)
	}
	return a.NoteService
}

// GetFolderService returns FolderService instance with client information
// GetFolderService 返回带有客户端信息的 FolderService 示例
func (a *App) GetFolderService(clientType, clientName, clientVersion string) service.FolderService {
	return a.FolderService.WithClient(clientType, clientName, clientVersion)
}

// GetFileService gets FileService, supports setting client info
// GetFileService 获取 FileService，支持设置客户端信息
func (a *App) GetFileService(clientType, clientName, clientVersion string) service.FileService {
	if clientType != "" || clientName != "" || clientVersion != "" {
		return a.FileService.WithClient(clientType, clientName, clientVersion)
	}
	return a.FileService
}

// GetSettingService gets SettingService, supports setting client info
// GetSettingService 获取 SettingService，支持设置客户端信息
func (a *App) GetSettingService(clientType, clientName, clientVersion string) service.SettingService {
	if clientType != "" || clientName != "" || clientVersion != "" {
		return a.SettingService.WithClient(clientType, clientName, clientVersion)
	}
	return a.SettingService
}

// loadSupportRecords loads support records from embedded file system
// loadSupportRecords 从嵌入文件系统加载打赏记录
func (a *App) loadSupportRecords(efs embed.FS) {
	a.supportRecordsMu.Lock()
	defer a.supportRecordsMu.Unlock()
	a.supportRecords = make(map[string][]pkgapp.SupportRecord)

	docsPath := "docs"
	entries, err := fs.ReadDir(efs, docsPath)
	if err != nil {
		a.logger.Warn("Failed to read docs directory from embedded FS", zap.Error(err))
		return
	}

	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasPrefix(name, "Support.") && strings.HasSuffix(name, ".json") {

			// Extract language from Support.{lang}.json
			// 从 Support.{lang}.json 提取语言
			parts := strings.Split(name, ".")
			if len(parts) < 3 {
				continue
			}
			lang := strings.ToLower(parts[1])

			data, err := efs.ReadFile(docsPath + "/" + name)
			if err != nil {
				a.logger.Warn("Failed to read support record file", zap.String("file", name), zap.Error(err))
				continue
			}

			var records []pkgapp.SupportRecord
			if err := json.Unmarshal(data, &records); err != nil {
				a.logger.Warn("Failed to unmarshal support records", zap.String("file", name), zap.Error(err))
				continue
			}

			a.supportRecords[lang] = records
			a.logger.Debug("Loaded support records", zap.String("lang", lang), zap.Int("count", len(records)))
		}
	}

}

// GetSupportRecords gets all support records
// GetSupportRecords 获取所有打赏记录
func (a *App) GetSupportRecords() map[string][]pkgapp.SupportRecord {
	a.supportRecordsMu.RLock()
	defer a.supportRecordsMu.RUnlock()
	return a.supportRecords
}

// getCNYValue gets support record amount converted to CNY for sorting
// getCNYValue 将打赏记录金额折合为人民币价值用于排序
func getCNYValue(amountStr, unit string) float64 {
	amount, _ := strconv.ParseFloat(amountStr, 64)
	unitUpper := strings.ToUpper(unit)
	if unitUpper == "USD" || unitUpper == "$" {
		return amount * 6.81 // 采用与 JS 统一的 6.81 汇率
	}
	return amount
}

// GetSupportRecordsPage gets support records with pagination and sorting
// GetSupportRecordsPage 分页并排序获取打赏记录
func (a *App) GetSupportRecordsPage(lang, sortBy, sortOrder string, page, pageSize int) ([]pkgapp.SupportRecord, int) {
	a.supportRecordsMu.RLock()
	defer a.supportRecordsMu.RUnlock()

	lang = strings.ToLower(lang)
	if lang == "" {
		lang = "en"
	}

	records, ok := a.supportRecords[lang]
	if !ok {
		records = a.supportRecords["en"]
	}

	actualSortBy := sortBy
	var filteredRecords []pkgapp.SupportRecord

	if sortBy == "amount_3m" || sortBy == "amount_6m" {
		actualSortBy = "amount"
		threeMonthsAgo := time.Now().AddDate(0, -3, 0)
		filteredRecords = make([]pkgapp.SupportRecord, 0, len(records))
		for _, r := range records {
			// Date format: 2026/03/27 00:36:52
			t, err := time.Parse("2006/01/02 15:04:05", r.Time)
			if err == nil && t.After(threeMonthsAgo) {
				filteredRecords = append(filteredRecords, r)
			}
		}
	} else {
		filteredRecords = make([]pkgapp.SupportRecord, len(records))
		copy(filteredRecords, records)
	}

	// Normalize USD to $ for display
	for i := range filteredRecords {
		if strings.ToUpper(filteredRecords[i].Unit) == "USD" {
			filteredRecords[i].Unit = "$"
		}
	}

	total := len(filteredRecords)
	if total == 0 {
		return []pkgapp.SupportRecord{}, 0
	}

	if actualSortBy != "" {
		isDesc := strings.ToLower(sortOrder) == "desc"
		sort.SliceStable(filteredRecords, func(i, j int) bool {
			var less bool
			switch actualSortBy {
			case "amount":
				valI := getCNYValue(filteredRecords[i].Amount, filteredRecords[i].Unit)
				valJ := getCNYValue(filteredRecords[j].Amount, filteredRecords[j].Unit)
				if valI == valJ {
					return filteredRecords[i].Time > filteredRecords[j].Time
				}
				less = valI < valJ
			case "name":
				less = filteredRecords[i].Name < filteredRecords[j].Name
			case "item":
				less = filteredRecords[i].Item < filteredRecords[j].Item
			case "time":
				fallthrough
			default:
				less = filteredRecords[i].Time < filteredRecords[j].Time
			}
			if isDesc {
				return !less
			}
			return less
		})
	}

	offset := (page - 1) * pageSize
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return []pkgapp.SupportRecord{}, total
	}

	end := offset + pageSize
	if end > total {
		end = total
	}

	return filteredRecords[offset:end], total
}

// UpdateSupportRecords updates support records for a specific language
// UpdateSupportRecords 更新特定语言的打赏记录
func (a *App) UpdateSupportRecords(lang string, records []pkgapp.SupportRecord) {
	if lang == "" {
		return
	}
	lang = strings.ToLower(lang)
	a.supportRecordsMu.Lock()
	defer a.supportRecordsMu.Unlock()
	if a.supportRecords == nil {
		a.supportRecords = make(map[string][]pkgapp.SupportRecord)
	}
	a.supportRecords[lang] = records
	a.logger.Debug("Updated support records via background task", zap.String("lang", lang), zap.Int("count", len(records)))
}

// TriggerUpgrade triggers the upgrade process
// TriggerUpgrade 触发升级流程
func (a *App) TriggerUpgrade(newBinaryPath string) {
	a.logger.Info("Triggering upgrade", zap.String("path", newBinaryPath))
	select {
	case a.UpgradeSignal <- newBinaryPath:
	default:
		a.logger.Warn("Upgrade signal already sent")
	}
}

// DefaultShutdownTimeout default shutdown timeout duration
// DefaultShutdownTimeout 默认关闭超时时间
const DefaultShutdownTimeout = 30 * time.Second

// Shutdown gracefully shuts down application container
// Shutdown 优雅关闭应用容器
// Close in order: Worker Pool -> Write Queue Manager -> Database
// 按顺序关闭：Worker Pool -> Write Queue Manager -> Database
// ctx used to control shutdown timeout, if nil use default 30 seconds timeout
// ctx 用于控制关闭超时，如果为 nil 则使用默认 30 秒超时
func (a *App) Shutdown(ctx context.Context) error {
	a.logger.Info("App container shutting down...")

	// If no context provided, use default timeout
	// 如果没有提供 context，使用默认超时
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), DefaultShutdownTimeout)
		defer cancel()
	}

	// Mark shutdown
	// 标记关闭
	select {
	case <-a.shutdownCh:
		// Already shut down
		// 已经关闭
		return nil
	default:
		close(a.shutdownCh)
	}

	var errs []error

	// 0. Close all WebSocket connections and wait for handlers to finish.
	// This must happen before Worker Pool and Write Queue Manager shutdown
	// to prevent "write queue is closed" and "worker pool is closed" errors
	// from zombie WebSocket handlers using closed resources.
	// 关闭所有 WebSocket 连接并等待处理器完成。
	// 必须在 Worker Pool 和 Write Queue Manager 关闭之前执行，
	// 以防止僵尸 WebSocket 处理器使用已关闭的资源导致错误。
	if a.wss != nil {
		a.logger.Info("Closing all WebSocket connections...")
		a.wss.CloseAllConnections()
		a.wss.WaitAllClosed(10 * time.Second)
		a.logger.Info("All WebSocket connections closed")
	}

	// 0.05 Stop native-directory watchers and the task worker. It must happen
	// after WebSocket connections are closed and before the business services and
	// write queue stop, because a reconcile may still call them.
	// 0.05 停止本地目录监听器与任务 worker。必须在 WebSocket 关闭之后、业务服务与
	// 写队列停止之前，因为对账任务仍可能调用它们。
	if a.Services != nil && a.NativeDirectoryService != nil {
		a.logger.Info("Shutting down native directory service...")
		if err := a.NativeDirectoryService.Shutdown(ctx); err != nil {
			a.logger.Warn("Native directory service shutdown error", zap.Error(err))
		}
	}

	// 0.1 Shutdown ShareService (sync final statistics)
	// 0. 关闭 ShareService（同步最后的统计数据）
	if a.ShareService != nil {
		a.logger.Info("Shutting down share service...")
		if err := a.ShareService.Shutdown(ctx); err != nil {
			a.logger.Warn("Share service shutdown error", zap.Error(err))
		}
	}

	// 0.2 Shutdown CloudflareService
	if a.CloudflareService != nil {
		a.logger.Info("Shutting down cloudflare service...")
		if err := a.CloudflareService.Stop(ctx); err != nil {
			a.logger.Warn("Cloudflare service shutdown error", zap.Error(err))
		}
	}

	// 0.3 Shutdown GitSyncService (wait for all sync goroutines to finish)
	// 0.3 关闭 GitSyncService（等待所有同步 goroutine 结束）
	if a.GitSyncService != nil {
		a.logger.Info("Shutting down git sync service...")
		if err := a.GitSyncService.Shutdown(ctx); err != nil {
			a.logger.Warn("Git sync service shutdown error", zap.Error(err))
		} else {
			a.logger.Info("Git sync service shutdown completed")
		}
	}

	// 0.4 Shutdown BackupService (wait for all backup goroutines to finish)
	// 0.4 关闭 BackupService（等待所有备份 goroutine 结束）
	if a.BackupService != nil {
		a.logger.Info("Shutting down backup service...")
		if err := a.BackupService.Shutdown(ctx); err != nil {
			a.logger.Warn("Backup service shutdown error", zap.Error(err))
		} else {
			a.logger.Info("Backup service shutdown completed")
		}
	}

	// 0.5 Shutdown SyncLogService (flush buffered sync log batch before write queue closes)
	// 0.5 关闭 SyncLogService（在写队列关闭前 flush 缓冲的同步日志批次）
	if a.SyncLogService != nil {
		a.logger.Info("Shutting down sync log service...")
		if err := a.SyncLogService.Shutdown(ctx); err != nil {
			a.logger.Warn("Sync log service shutdown error", zap.Error(err))
		} else {
			a.logger.Info("Sync log service shutdown completed")
		}
	}

	// 1. Shutdown Worker Pool (stop accepting new tasks, wait for existing tasks to complete)
	// 1. 关闭 Worker Pool（停止接受新任务，等待现有任务完成）
	if a.workerPool != nil {
		a.logger.Info("Shutting down worker pool...")
		if err := a.workerPool.Shutdown(ctx); err != nil {
			a.logger.Warn("Worker pool shutdown error", zap.Error(err))
			errs = append(errs, fmt.Errorf("worker pool shutdown: %w", err))
		} else {
			a.logger.Info("Worker pool shutdown completed")
		}
	}

	// 2. Shutdown Write Queue Manager (drain all queues)
	// 2. 关闭 Write Queue Manager（排空所有队列）
	if a.writeQueueMgr != nil {
		a.logger.Info("Shutting down write queue manager...")
		if err := a.writeQueueMgr.Shutdown(ctx); err != nil {
			a.logger.Warn("write queue manager shutdown error", zap.Error(err))
			errs = append(errs, fmt.Errorf("write queue manager shutdown: %w", err))
		} else {
			a.logger.Info("write queue manager shutdown completed")
		}
	}

	// 3. Wait for all background operations to complete
	// 3. 等待所有后台操作完成
	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		a.logger.Info("All background operations completed")
	case <-ctx.Done():
		a.logger.Warn("Shutdown timeout waiting for background operations")
		errs = append(errs, fmt.Errorf("background operations timeout: %w", ctx.Err()))
	}

	// 4. Close database connection
	// 4. 关闭数据库连接
	if err := a.Close(); err != nil {
		errs = append(errs, err)
	}

	if len(errs) > 0 {
		a.logger.Warn("App container shutdown completed with errors",
			zap.Int("errorCount", len(errs)))
		return fmt.Errorf("shutdown completed with %d errors: %v", len(errs), errs)
	}

	// Clear the dirty-shutdown marker only after all pending writes finished cleanly.
	// 仅在必要写入完成后清除非正常退出标记。
	if a.Services != nil && a.HealthService != nil {
		if err := a.HealthService.MarkCleanShutdown(); err != nil {
			a.logger.Warn("Failed to clear integrity shutdown marker", zap.Error(err))
		}
	}

	a.logger.Info("App container shutdown completed successfully")
	return nil
}

// IsShuttingDown checks if application is shutting down
// IsShuttingDown 检查应用是否正在关闭
func (a *App) IsShuttingDown() bool {
	select {
	case <-a.shutdownCh:
		return true
	default:
		return false
	}
}

// ShutdownCh returns shutdown signal channel (used for listening to shutdown events)
// ShutdownCh 返回关闭信号通道（用于监听关闭事件）
func (a *App) ShutdownCh() <-chan struct{} {
	return a.shutdownCh
}

// TrackOperation tracks background operations (used to wait during graceful shutdown)
// TrackOperation 跟踪后台操作（用于优雅关闭时等待）
// returns a function to be called when operation is complete
// 返回一个函数，在操作完成时调用
func (a *App) TrackOperation() func() {
	a.wg.Add(1)
	return func() {
		a.wg.Done()
	}
}
