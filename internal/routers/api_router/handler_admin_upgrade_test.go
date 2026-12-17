package api_router

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/middleware"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 容器内默认允许原地升级（不返回 540）；显式配置 container-in-place-upgrade=false 时拒绝并按 Lang 返回说明。
func TestAdminControlHandler_Upgrade_ContainerDefaultAllowedAndOptOutRefused(t *testing.T) {
	orig := runningInContainer
	runningInContainer = func() bool { return true }
	defer func() { runningInContainer = orig }()

	t.Run("allowed by default in container", func(t *testing.T) {
		handler, testApp, _ := newTestAdminHandler()
		require.True(t, testApp.IsContainerInPlaceUpgradeEnabled())

		c, w := newAdminTestContext("GET", "/api/admin/upgrade?version=latest", "", 1)
		handler.Upgrade(c)

		assert.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.Success.Code())
	})

	t.Run("refused when container-in-place-upgrade is false", func(t *testing.T) {
		handler, testApp, _ := newTestAdminHandler()
		disabled := false
		testApp.Config().App.ContainerInPlaceUpgrade = &disabled

		c, w := newAdminTestContext("GET", "/api/admin/upgrade?version=latest", "", 1)
		c.Request.Header.Set("Lang", "zh-cn")
		middleware.LangWithTranslator(nil)(c)
		handler.Upgrade(c)

		assert.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.ErrorUpgradeInContainer.Code())

		var resp struct {
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, code.ErrorUpgradeInContainer.MsgIn("zh_cn"), resp.Message)
	})
}

// /api/admin/check 仅对管理员暴露容器环境标记与 upgradeDisabled，非管理员恒为 false。
func TestAdminControlHandler_CheckAdmin_InContainerOnlyForAdmin(t *testing.T) {
	orig := runningInContainer
	defer func() { runningInContainer = orig }()

	handler, testApp, _ := newTestAdminHandler()

	runningInContainer = func() bool { return true }
	cAdmin, wAdmin := newAdminTestContext("GET", "/api/admin/check", "", 1)
	handler.CheckAdmin(cAdmin)
	var adminResp struct {
		Data dto.AdminCheckResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wAdmin.Body.Bytes(), &adminResp))
	assert.True(t, adminResp.Data.IsAdmin)
	assert.True(t, adminResp.Data.InContainer)
	assert.False(t, adminResp.Data.UpgradeDisabled, "默认开启容器内原地升级")

	disabled := false
	testApp.Config().App.ContainerInPlaceUpgrade = &disabled
	cDisabled, wDisabled := newAdminTestContext("GET", "/api/admin/check", "", 1)
	handler.CheckAdmin(cDisabled)
	var disabledResp struct {
		Data dto.AdminCheckResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wDisabled.Body.Bytes(), &disabledResp))
	assert.True(t, disabledResp.Data.IsAdmin)
	assert.True(t, disabledResp.Data.InContainer)
	assert.True(t, disabledResp.Data.UpgradeDisabled)

	cUser, wUser := newAdminTestContext("GET", "/api/admin/check", "", 2)
	handler.CheckAdmin(cUser)
	var userResp struct {
		Data dto.AdminCheckResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wUser.Body.Bytes(), &userResp))
	assert.False(t, userResp.Data.IsAdmin)
	assert.False(t, userResp.Data.InContainer)
	assert.False(t, userResp.Data.UpgradeDisabled)

	runningInContainer = func() bool { return false }
	cNative, wNative := newAdminTestContext("GET", "/api/admin/check", "", 1)
	handler.CheckAdmin(cNative)
	var nativeResp struct {
		Data dto.AdminCheckResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wNative.Body.Bytes(), &nativeResp))
	assert.True(t, nativeResp.Data.IsAdmin)
	assert.False(t, nativeResp.Data.InContainer)
	assert.False(t, nativeResp.Data.UpgradeDisabled)
}

// 已有升级在下载时，再次触发直接拒绝。
func TestAdminControlHandler_Upgrade_RejectsConcurrent(t *testing.T) {
	orig := runningInContainer
	runningInContainer = func() bool { return false }
	defer func() { runningInContainer = orig }()

	upgradeMu.Lock()
	defer upgradeMu.Unlock()

	handler, _, _ := newTestAdminHandler()
	c, w := newAdminTestContext("GET", "/api/admin/upgrade?version=latest", "", 1)
	handler.Upgrade(c)

	assertResponseCode(t, w, code.ErrorUpgradeInProgress.Code())
}

// 下载上下文不随请求上下文取消，且有自己的时限。
func TestUpgradeDownloadContext_DetachedFromRequest(t *testing.T) {
	parent, cancelParent := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancelParent()

	ctx, cancel := upgradeDownloadContext(parent)
	defer cancel()

	<-parent.Done()
	assert.NoError(t, ctx.Err(), "请求上下文超时后下载不应被取消")
	deadline, ok := ctx.Deadline()
	assert.True(t, ok)
	assert.WithinDuration(t, time.Now().Add(upgradeDownloadTimeout), deadline, 5*time.Second)
}
