package api_router

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminControlHandler_GetMCPConfig_AdminAndSanitization(t *testing.T) {
	handler, testApp, _ := newTestAdminHandler()
	cfg := testApp.Config()
	cfg.Security.AuthTokenKey = "SUPER_SECRET_AUTH_SIGNING_KEY"
	cfg.Server.MCPEnabled = util.Ptr(true)
	cfg.Server.MCPSSEPingInterval = 30
	cfg.Server.MCPDisableLocalhostProtection = true
	cfg.Server.ExtApiUrl = "https://notes.example.test"
	cfg.OAuth = config.OAuthConfig{
		Enabled:              true,
		Resource:             "https://notes.example.test/api/mcp",
		AuthorizationServers: []string{"https://auth.example.test"},
		Issuer:               "https://auth.example.test",
		Audience:             []string{"https://notes.example.test/api/mcp"},
		ScopesSupported:      []string{"notes:read", "notes:write"},
		RequiredScopes:       []string{"notes:read"},
		ResourceName:         "FNS MCP",
		AllowStaticFNSToken:  true,
		DefaultClient:        "ChatGPT",
		DefaultClientName:    "ChatGPT",
		DefaultVaultName:     "doge",
		Vaults:               []string{"doge", "work"},
		DefaultFNSScope:      "p:mcp n:*",
		SubjectMapping: config.OAuthSubjectMappingConfig{
			Mode:     "email_or_fixed_uid",
			Claim:    "email",
			FixedUID: 1,
		},
		Stytch: config.StytchOAuthConfig{
			Enabled:        true,
			Kind:           "b2b",
			Domain:         "auth.example.test",
			ProjectID:      "project-live-DO-NOT-LEAK",
			Secret:         "secret-live-DO-NOT-LEAK",
			UserID:         "user-live-DO-NOT-LEAK",
			OrganizationID: "org-live-DO-NOT-LEAK",
			MemberID:       "member-live-DO-NOT-LEAK",
		},
	}

	// Non-admin caller must be rejected.
	c, w := newAdminTestContext("GET", "/api/admin/config/mcp", "", 2)
	handler.GetMCPConfig(c)
	assert.Equal(t, http.StatusOK, w.Code)
	assertResponseCode(t, w, code.ErrorUserIsNotAdmin.Code())

	// Admin caller gets config + non-sensitive OAuth status without any secret leak.
	c, w = newAdminTestContext("GET", "/api/admin/config/mcp", "", 1)
	handler.GetMCPConfig(c)
	assert.Equal(t, http.StatusOK, w.Code)
	assertResponseCode(t, w, code.Success.Code())

	bodyStr := w.Body.String()
	for _, secret := range []string{
		"SUPER_SECRET_AUTH_SIGNING_KEY",
		"secret-live-DO-NOT-LEAK",
		"project-live-DO-NOT-LEAK",
		"user-live-DO-NOT-LEAK",
		"org-live-DO-NOT-LEAK",
		"member-live-DO-NOT-LEAK",
	} {
		assert.NotContains(t, bodyStr, secret)
	}

	var resp struct {
		Data dto.AdminMCPConfig `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.True(t, resp.Data.Enabled)
	assert.Equal(t, 30, resp.Data.SSEPingInterval)
	assert.True(t, resp.Data.DisableLocalhostProtection)
	assert.Equal(t, "https://notes.example.test", resp.Data.ExtApiUrl)
	assert.True(t, resp.Data.OAuth.Enabled)
	assert.True(t, resp.Data.OAuth.AllowStaticFNSToken)
	assert.Equal(t, "FNS MCP", resp.Data.OAuth.ResourceName)
	assert.Equal(t, "https://notes.example.test/api/mcp", resp.Data.OAuth.Resource)
	assert.Equal(t, "https://auth.example.test", resp.Data.OAuth.Issuer)
	assert.Equal(t, []string{"https://auth.example.test"}, resp.Data.OAuth.AuthorizationServers)
	assert.Equal(t, []string{"doge", "work"}, resp.Data.OAuth.Vaults)
	assert.Equal(t, "doge", resp.Data.OAuth.DefaultVaultName)
	assert.Equal(t, "p:mcp n:*", resp.Data.OAuth.DefaultFNSScope)
	assert.Equal(t, int64(1), resp.Data.OAuth.SubjectMapping.FixedUID)
	assert.True(t, resp.Data.OAuth.Stytch.Enabled)
	assert.Equal(t, "b2b", resp.Data.OAuth.Stytch.Kind)
	assert.Equal(t, "auth.example.test", resp.Data.OAuth.Stytch.Domain)
	assert.True(t, resp.Data.OAuth.Stytch.SecretConfigured)
}

func TestAdminControlHandler_UpdateMCPConfig_ValidationAndSave(t *testing.T) {
	handler, testApp, _ := newTestAdminHandler()
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte("server:\n  mcp-sse-ping-interval: 30\n"), 0644))

	loadedCfg, _, err := app.LoadConfig(configPath)
	require.NoError(t, err)
	loadedCfg.User.AdminUID = 1
	*testApp.Config() = *loadedCfg

	// Out-of-range ping interval is rejected without saving.
	for _, invalidBody := range []string{`{"ssePingInterval":4}`, `{"ssePingInterval":3601}`} {
		c, w := newAdminTestContext("POST", "/api/admin/config/mcp", invalidBody, 1)
		handler.UpdateMCPConfig(c)
		assert.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.ErrorInvalidParams.Code())
	}

	// Non-admin is forbidden.
	c, w := newAdminTestContext("POST", "/api/admin/config/mcp", `{"enabled":false}`, 2)
	handler.UpdateMCPConfig(c)
	assert.Equal(t, http.StatusOK, w.Code)
	assertResponseCode(t, w, code.ErrorUserIsNotAdmin.Code())

	// Toggling enabled only -> reloadRequired: false and persists to config.yaml.
	c, w = newAdminTestContext("POST", "/api/admin/config/mcp", `{"enabled":false,"ssePingInterval":30,"disableLocalhostProtection":false}`, 1)
	handler.UpdateMCPConfig(c)
	assert.Equal(t, http.StatusOK, w.Code)
	assertResponseCode(t, w, code.Success.Code())

	var resp struct {
		Data dto.AdminMCPConfig `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.False(t, resp.Data.Enabled)
	assert.False(t, resp.Data.ReloadRequired)
	assert.False(t, testApp.IsMCPEnabled())

	reloaded, _, err := app.LoadConfig(configPath)
	require.NoError(t, err)
	assert.False(t, reloaded.Server.MCPEnabledValue())

	// Changing ssePingInterval & disableLocalhostProtection -> reloadRequired: true.
	c, w = newAdminTestContext("POST", "/api/admin/config/mcp", `{"enabled":true,"ssePingInterval":45,"disableLocalhostProtection":true}`, 1)
	handler.UpdateMCPConfig(c)
	assert.Equal(t, http.StatusOK, w.Code)
	assertResponseCode(t, w, code.Success.Code())

	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.True(t, resp.Data.Enabled)
	assert.Equal(t, 45, resp.Data.SSEPingInterval)
	assert.True(t, resp.Data.DisableLocalhostProtection)
	assert.True(t, resp.Data.ReloadRequired)

	reloaded, _, err = app.LoadConfig(configPath)
	require.NoError(t, err)
	assert.True(t, reloaded.Server.MCPEnabledValue())
	assert.Equal(t, 45, reloaded.Server.MCPSSEPingInterval)
	assert.True(t, reloaded.Server.MCPDisableLocalhostProtection)
}
