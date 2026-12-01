package api_router

import (
	"context"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	"github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

type stubMigrationNativeDirService struct {
	service.NativeDirectoryService
	candidates []*dto.NativeDirectoryLegacyCandidate
	conflicts  []*dto.NativeDirectoryConflictView
	truncated  bool
	err        error
}

func (s *stubMigrationNativeDirService) DetectLegacyCandidates(context.Context) ([]*dto.NativeDirectoryLegacyCandidate, bool, error) {
	return s.candidates, s.truncated, s.err
}

func (s *stubMigrationNativeDirService) Conflicts(context.Context, uint64) ([]*dto.NativeDirectoryConflictView, error) {
	return s.conflicts, s.err
}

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

	t.Run("nil vault list serializes as empty array", func(t *testing.T) {
		var empty []*dto.VaultDTO
		mockVaultSvc.On("List", mock.Anything, int64(5)).Return(empty, nil).Once()

		c, w := newAdminTestContext("GET", "/api/admin/native-directories/vaults?uid=5", "", 1)
		handler.Vaults(c)

		assertResponseCode(t, w, code.Success.Code())
		result := decodeRes(t, w)
		rows, ok := result["data"].([]interface{})
		assert.True(t, ok, "data must serialize as [] rather than null")
		assert.Empty(t, rows)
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

func TestNativeDirectoryHandler_MigrationCheck(t *testing.T) {
	stubSvc := &stubMigrationNativeDirService{
		candidates: []*dto.NativeDirectoryLegacyCandidate{
			{Root: "/srv/mirror", RelativePath: "doge", Path: "/srv/mirror/doge", HasStateFile: true, AlreadyAdopted: false},
		},
		truncated: false,
	}
	testApp := app.NewTestApp(&app.Services{NativeDirectoryService: stubSvc})
	testApp.Config().User.AdminUID = 1
	handler := NewNativeDirectoryHandler(testApp, nil)
	handler.clientsProvider = func() []pkgapp.WSClientInfo {
		now := timex.Time(time.Unix(1767225600, 0).UTC())
		return []pkgapp.WSClientInfo{
			{
				UID: "1", ClientName: "fns-cli", ClientType: "fns-cli", ClientVersion: "0.3.0",
				RemoteAddr: "127.0.0.1:47866", TokenID: 12, StartTime: now,
			},
			{
				UID: "1", ClientName: "mac Mac", ClientType: "ObsidianPlugin", ClientVersion: "2.7.1",
				RemoteAddr: "100.81.208.100:50419", TokenID: 5, StartTime: now,
			},
		}
	}

	t.Run("non-admin is rejected", func(t *testing.T) {
		c, w := newAdminTestContext("GET", "/api/admin/native-directories/migration-check", "", 2)
		handler.MigrationCheck(c)
		assertResponseCode(t, w, code.ErrorUserIsNotAdmin.Code())
	})

	t.Run("admin receives legacy cli connections and candidate dirs", func(t *testing.T) {
		c, w := newAdminTestContext("GET", "/api/admin/native-directories/migration-check", "", 1)
		handler.MigrationCheck(c)
		assertResponseCode(t, w, code.Success.Code())

		result := decodeRes(t, w)
		data, ok := result["data"].(map[string]interface{})
		assert.True(t, ok)

		clients, _ := data["onlineLegacyClients"].([]interface{})
		assert.Len(t, clients, 1, "only legacy CLI clients should be included, ignoring ObsidianPlugin")
		firstClient, _ := clients[0].(map[string]interface{})
		assert.Equal(t, "fns-cli", firstClient["clientType"])
		assert.Equal(t, "127.0.0.1:47866", firstClient["remoteAddr"])

		candidates, _ := data["candidates"].([]interface{})
		assert.Len(t, candidates, 1)
		firstCand, _ := candidates[0].(map[string]interface{})
		assert.Equal(t, "/srv/mirror", firstCand["root"])
		assert.Equal(t, "doge", firstCand["relativePath"])
		assert.Equal(t, true, firstCand["hasStateFile"])
		assert.Equal(t, false, firstCand["alreadyAdopted"])
	})
}

func TestNativeDirectoryHandler_Conflicts(t *testing.T) {
	stubSvc := &stubMigrationNativeDirService{}
	testApp := app.NewTestApp(&app.Services{NativeDirectoryService: stubSvc})
	testApp.Config().User.AdminUID = 1
	handler := NewNativeDirectoryHandler(testApp, nil)

	c, w := newAdminTestContext("GET", "/api/admin/native-directories/7/conflicts", "", 1)
	c.AddParam("id", "7")
	handler.Conflicts(c)

	assertResponseCode(t, w, code.Success.Code())
	result := decodeRes(t, w)
	rows, ok := result["data"].([]interface{})
	assert.True(t, ok, "data must serialize as [] rather than null")
	assert.Empty(t, rows)
}
