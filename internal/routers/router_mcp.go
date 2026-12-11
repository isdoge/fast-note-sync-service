package routers

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/middleware"
	"github.com/haierkeys/fast-note-sync-service/internal/routers/mcp_router"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
)

func registerMCPRoutes(api *gin.RouterGroup, appContainer *app.App, wss *pkgapp.WebsocketServer) {
	cfg := appContainer.Config()
	// MCP routes (No Timeout)
	// MCP 路由 (无超时限制)
	mcpHandler := mcp_router.NewMCPHandler(appContainer, wss)
	mcpGroup := api.Group("/mcp")
	mcpGroup.Use(func(c *gin.Context) {
		if !appContainer.IsMCPEnabled() {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"error":   "mcp_disabled",
				"message": "MCP service is disabled by administrator",
			})
			return
		}
		c.Next()
	})
	mcpGroup.Use(middleware.MCPOAuthWithConfigStrict(cfg.OAuth, cfg.Security.AuthTokenKey, appContainer.TokenService, appContainer.UserRepo, cfg.Security.StrictEmptyProtocol))
	{
		// Legacy SSE transport (backward compatible) / 旧版 SSE 传输（向后兼容）
		mcpGroup.Match([]string{http.MethodGet, http.MethodHead}, "/sse", mcpHandler.HandleSSE)
		mcpGroup.POST("/message", mcpHandler.HandleMessage)

		// StreamableHTTP transport: POST (request), GET (listen), DELETE (terminate session)
		// StreamableHTTP 传输: POST（请求）、GET（监听通知）、DELETE（终止会话）
		mcpGroup.Any("", mcpHandler.HandleStreamableHTTP)
	}
}
