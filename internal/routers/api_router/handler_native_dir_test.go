package api_router

import (
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

// TestNativeDirectoryHandler_Vaults verifies the dedicated cross-user vault
// listing: only the effective admin may ask, the target uid comes from the
// query, and /api/vault itself is untouched.
// TestNativeDirectoryHandler_Vaults 验证专用的跨用户库列表：仅生效管理员可调用，
// 目标 uid 来自查询参数，且不改变 /api/vault 自身行为。
func TestNativeDirectoryHandler_Vaults(t *testing.T) {
	mockVaultSvc := new(mocks.MockVaultService)
	testApp := app.NewTestApp(&app.Services{VaultService: mockVaultSvc})
	testApp.Config().User.AdminUID = 1
	handler := NewNativeDirectoryHandler(testApp, nil)

	t.Run("admin lists the selected user's vaults", func(t *testing.T) {
		mockVaultSvc.On("List", mock.Anything, int64(2)).
			Return([]*dto.VaultDTO{{ID: 3, Name: "other-vault"}}, nil).Once()

		c, w := newAdminTestContext("GET", "/api/admin/native-directories/vaults?uid=2", "", 1)
		handler.Vaults(c)

		assertResponseCode(t, w, code.Success.Code())
		result := decodeRes(t, w)
		rows, ok := result["data"].([]interface{})
		assert.True(t, ok, "data must be a vault array")
		assert.Len(t, rows, 1)
		first, _ := rows[0].(map[string]interface{})
		assert.Equal(t, "other-vault", first["vault"])
		mockVaultSvc.AssertExpectations(t)
	})

	t.Run("non-admin is rejected", func(t *testing.T) {
		c, w := newAdminTestContext("GET", "/api/admin/native-directories/vaults?uid=2", "", 9)
		handler.Vaults(c)
		assertResponseCode(t, w, code.ErrorUserIsNotAdmin.Code())
	})

	t.Run("missing or invalid uid is rejected", func(t *testing.T) {
		for _, url := range []string{
			"/api/admin/native-directories/vaults",
			"/api/admin/native-directories/vaults?uid=0",
			"/api/admin/native-directories/vaults?uid=abc",
		} {
			c, w := newAdminTestContext("GET", url, "", 1)
			handler.Vaults(c)
			assertResponseCode(t, w, code.ErrorInvalidParams.Code())
		}
	})

	t.Run("service errors keep their code", func(t *testing.T) {
		mockVaultSvc.On("List", mock.Anything, int64(4)).
			Return(nil, code.ErrorDBQuery.WithDetails("boom")).Once()
		c, w := newAdminTestContext("GET", "/api/admin/native-directories/vaults?uid=4", "", 1)
		handler.Vaults(c)
		assertResponseCode(t, w, code.ErrorDBQuery.Code())
	})
}
