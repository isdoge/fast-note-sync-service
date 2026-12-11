package routers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPRoutesGate_ToggleLive(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const secretKey = "mcp-gate-test-secret"
	tokenSvc := &adminGroupTokenService{
		activeToken: &domain.AuthToken{
			ID:          1,
			UID:         1,
			TokenString: "nonce-1",
			Scope:       "p:mcp c:*",
			IssueType:   2,
			ExpiredAt:   time.Now().Add(time.Hour),
			Status:      1,
		},
	}
	testApp := newAdminGroupTestApp(t, tokenSvc)
	cfg := testApp.Config()
	cfg.Security.AuthTokenKey = secretKey
	cfg.OAuth.Normalize()
	cfg.Server.MCPSSEPingInterval = 30
	cfg.Server.MCPDisableLocalhostProtection = true
	cfg.Server.MCPEnabled = util.Ptr(false)

	r := gin.New()
	_ = r.SetTrustedProxies(nil)
	api := r.Group("/api")
	wss := app.NewWebsocketServer(app.WSConfig{}, testApp)
	registerMCPRoutes(api, testApp, wss)

	validToken := adminGroupJWT(t, secretKey, "nonce-1", 1, 1)

	assertDisabled := func(method, target, body string) {
		t.Helper()
		var req *http.Request
		if body != "" {
			req = httptest.NewRequest(method, target, strings.NewReader(body))
		} else {
			req = httptest.NewRequest(method, target, nil)
		}
		req.Header.Set("Authorization", "Bearer "+validToken)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s %s", method, target)
		assert.Contains(t, rec.Body.String(), `"mcp_disabled"`)
	}

	assertDisabled(http.MethodPost, "/api/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	assertDisabled(http.MethodHead, "/api/mcp/sse", "")
	assertDisabled(http.MethodPost, "/api/mcp/message", `{}`)

	// Toggle enabled -> true in place without rebuilding routes.
	cfg.Server.MCPEnabled = util.Ptr(true)

	req := httptest.NewRequest(http.MethodHead, "/api/mcp/sse", nil)
	req.Header.Set("Authorization", "Bearer "+validToken)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.NotEqual(t, http.StatusServiceUnavailable, rec.Code)

	initReq := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1.0.0"}}}`))
	initReq.Header.Set("Authorization", "Bearer "+validToken)
	initReq.Header.Set("Content-Type", "application/json")
	initRec := httptest.NewRecorder()
	r.ServeHTTP(initRec, initReq)
	assert.Equal(t, http.StatusOK, initRec.Code)
}
