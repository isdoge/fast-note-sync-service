package api_router

// 分片下载钉版本（GET /api/file?rangeRevision=<revision>）接口层：
// - 带 rangeRevision 时 service 在按路径互斥锁内完成查库、版本核对和 os.Open，并把已打开的句柄
//   通过 file 返回；Handler 直接使用该句柄，不再自己 os.Open。
// - 应答强 ETag 固定为含双引号的 "fns-rev-<revision>"，交给 http.ServeContent 处理 If-Range。
// - 同长度改动（revision 不同）后续分片带旧 If-Range 时必须回落 200 全量，不得混片。
// - revision 不等 → HTTP 412，且不读文件、应答 no-store。
// - 带 rangeRevision 的所有应答整体 no-store，避免分片被长期缓存后与其它版本拼接。
// - 不带 rangeRevision 的旧请求行为完全不变（原 ETag、原 Cache-Control、Handler 自己开文件）。

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/go-playground/validator/v10"
	en_translations "github.com/go-playground/validator/v10/translations/en"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// writeFileBytesFixture 在临时目录写入指定字节，返回路径
func writeFileBytesFixture(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "blob.bin")
	require.NoError(t, os.WriteFile(p, data, 0644))
	return p
}

// openFixture 打开 fixture 文件，模拟 service 在锁内已经打开的句柄
func openFixture(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// newRangeTestHandler 构造只挂了 MockFileService 的 FileHandler
func newRangeTestHandler(t *testing.T, fileSvc *svcmocks.MockFileService) *FileHandler {
	t.Helper()
	fileSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(fileSvc).Maybe()
	testApp := app.NewTestApp(&app.Services{FileService: fileSvc})
	wss := pkgapp.NewWebsocketServer(pkgapp.WSConfig{}, testApp)
	return NewFileHandler(testApp, wss)
}

// doGetRange 发起一次 GET /api/file
func doGetRange(t *testing.T, h *FileHandler, url string, headers map[string]string) *http.Response {
	t.Helper()
	c, w := newNoteTestContext("GET", url, "", 1)
	for k, v := range headers {
		c.Request.Header.Set(k, v)
	}
	h.GetInfo(c)
	return w.Result()
}

// doGetRangeWithTranslator 同 doGetRange，但先注入校验翻译器。生产环境由 lang 中间件注入，
// BindAndValid 在 binding 校验失败时会读取 c.Value("trans")；要覆盖“校验失败”出口就必须提供它。
func doGetRangeWithTranslator(t *testing.T, h *FileHandler, url string) *http.Response {
	t.Helper()
	c, w := newNoteTestContext("GET", url, "", 1)
	uni := ut.New(en.New(), en.New())
	trans, _ := uni.GetTranslator("en")
	if v, ok := binding.Validator.Engine().(*validator.Validate); ok {
		_ = en_translations.RegisterDefaultTranslations(v, trans)
	}
	c.Set("trans", trans)
	h.GetInfo(c)
	return w.Result()
}

// mockRangeReady 让 service 返回 revision 匹配、已打开 fixture 句柄的结果
func mockRangeReady(fileSvc *svcmocks.MockFileService, path, rev string, f *os.File) {
	fileSvc.On("GetContentInfo", mock.Anything, int64(1), mock.Anything).
		Return(path, "application/octet-stream", int64(1700000000000), "rawhash", "blob.bin", rev, f, nil)
}

// TestFileHandler_GetInfo_RangeRevision_Real206：带 rangeRevision 的首个分片请求返回真实 206，
// Content-Range 正确，强 ETag 为带双引号的 "fns-rev-<revision>"，整体 no-store。
func TestFileHandler_GetInfo_RangeRevision_Real206(t *testing.T) {
	fixture := writeFileBytesFixture(t, []byte("0123456789abcdef")) // 16 字节
	rev := "0123456789abcdef0123456789abcdef"

	fileSvc := new(svcmocks.MockFileService)
	mockRangeReady(fileSvc, fixture, rev, openFixture(t, fixture))

	h := newRangeTestHandler(t, fileSvc)
	res := doGetRange(t, h, "/api/file?vault=v&path=blob.bin&rangeRevision="+rev, map[string]string{
		"Range": "bytes=0-3",
	})

	require.Equal(t, http.StatusPartialContent, res.StatusCode, "first slice must be a real 206")
	assert.Equal(t, `"`+"fns-rev-"+rev+`"`, res.Header.Get("ETag"),
		"strong ETag must be quoted \"fns-rev-<revision>\" so ServeContent's If-Range compares it")
	assert.Equal(t, "bytes 0-3/16", res.Header.Get("Content-Range"))
	assert.Equal(t, "4", res.Header.Get("Content-Length"))
	assert.Equal(t, "no-store", res.Header.Get("Cache-Control"),
		"range-pinned slices must not be cached: a cached 206 could be spliced with another revision")
}

// TestFileHandler_GetInfo_RangeRevision_IfRangeMatch：后续分片带匹配的 If-Range 时仍是 206，
// 且 ETag 保持一致，可继续拼接。
func TestFileHandler_GetInfo_RangeRevision_IfRangeMatch(t *testing.T) {
	fixture := writeFileBytesFixture(t, []byte("0123456789abcdef"))
	rev := "0123456789abcdef0123456789abcdef"

	fileSvc := new(svcmocks.MockFileService)
	mockRangeReady(fileSvc, fixture, rev, openFixture(t, fixture))

	h := newRangeTestHandler(t, fileSvc)
	strongETag := `"` + "fns-rev-" + rev + `"`
	res := doGetRange(t, h, "/api/file?vault=v&path=blob.bin&rangeRevision="+rev, map[string]string{
		"Range":    "bytes=4-7",
		"If-Range": strongETag,
	})

	require.Equal(t, http.StatusPartialContent, res.StatusCode, "matching If-Range must keep serving 206")
	assert.Equal(t, strongETag, res.Header.Get("ETag"))
	assert.Equal(t, "bytes 4-7/16", res.Header.Get("Content-Range"))
	assert.Equal(t, "no-store", res.Header.Get("Cache-Control"))
}

// TestFileHandler_GetInfo_RangeRevision_IfRangeMismatchSameLength：同长度改动后，后续分片带旧
// If-Range 的请求必须回落到 200 全量（ServeContent 的 If-Range 语义），而不是把新内容的分片当成
// 旧版本的分片返回。revision 不同即视为不同版本，与长度无关。
func TestFileHandler_GetInfo_RangeRevision_IfRangeMismatchSameLength(t *testing.T) {
	// 当前服务端是 rev2，内容与 rev1 同长度但不同
	fixture2 := writeFileBytesFixture(t, []byte("XXXXXXXXXXXXXXXX"))
	rev1 := "11111111111111111111111111111111"
	rev2 := "22222222222222222222222222222222"

	fileSvc := new(svcmocks.MockFileService)
	mockRangeReady(fileSvc, fixture2, rev2, openFixture(t, fixture2))

	h := newRangeTestHandler(t, fileSvc)
	oldETag := `"` + "fns-rev-" + rev1 + `"`
	res := doGetRange(t, h, "/api/file?vault=v&path=blob.bin&rangeRevision="+rev2, map[string]string{
		"Range":    "bytes=4-7",
		"If-Range": oldETag,
	})

	// 客户端已带 rangeRevision=rev2，revision 匹配；但 If-Range 指向 rev1，ServeContent 必须
	// 忽略 Range 回 200 全量，客户端据此丢弃已拼的旧分片、整体重取。
	require.Equal(t, http.StatusOK, res.StatusCode,
		"stale If-Range (rev1) against current rev2 must fall back to a full 200, never 206")
	assert.Equal(t, `"`+"fns-rev-"+rev2+`"`, res.Header.Get("ETag"))
	assert.Empty(t, res.Header.Get("Content-Range"), "200 must not carry Content-Range")
	assert.Equal(t, "no-store", res.Header.Get("Cache-Control"))
}

// TestFileHandler_GetInfo_RangeRevision_Mismatch412：rangeRevision 与当前 revision 不等 → 412，
// 应答 no-store，不带 ETag。
func TestFileHandler_GetInfo_RangeRevision_Mismatch412(t *testing.T) {
	fileSvc := new(svcmocks.MockFileService)
	fileSvc.On("GetContentInfo", mock.Anything, int64(1), mock.Anything).
		Return("", "", int64(0), "", "", "", nil, service.ErrRangeRevisionMismatch)

	h := newRangeTestHandler(t, fileSvc)
	res := doGetRange(t, h, "/api/file?vault=v&path=blob.bin&rangeRevision=deadbeef", map[string]string{
		"Range": "bytes=0-3",
	})

	require.Equal(t, http.StatusPreconditionFailed, res.StatusCode, "revision mismatch must be HTTP 412")
	assert.Equal(t, "no-store", res.Header.Get("Cache-Control"), "412 must not be cached")
	assert.Empty(t, res.Header.Get("ETag"), "412 must not leak an ETag for a different revision")
}

// TestFileHandler_GetInfo_RangeRevision_UsesServiceHandle：带 rangeRevision 时 Handler 必须使用
// service 返回的句柄，而不是按 savePath 自己重新打开——否则锁内打开的句柄与实际读的不一致。
// 用一个 savePath 指向不存在文件、但句柄有效的组合证明：若 Handler 自行 os.Open 会得到 404。
func TestFileHandler_GetInfo_RangeRevision_UsesServiceHandle(t *testing.T) {
	fixture := writeFileBytesFixture(t, []byte("0123456789abcdef"))
	rev := "0123456789abcdef0123456789abcdef"

	fileSvc := new(svcmocks.MockFileService)
	// savePath 故意指向不存在的文件；只有句柄是有效的
	fileSvc.On("GetContentInfo", mock.Anything, int64(1), mock.Anything).
		Return("/nonexistent/should/not/be/reopened", "application/octet-stream", int64(1700000000000), "rawhash", "blob.bin", rev, openFixture(t, fixture), nil)

	h := newRangeTestHandler(t, fileSvc)
	res := doGetRange(t, h, "/api/file?vault=v&path=blob.bin&rangeRevision="+rev, nil)

	require.Equal(t, http.StatusOK, res.StatusCode,
		"Handler must serve from the service-opened handle, not re-open savePath (which does not exist)")
	assert.Equal(t, "16", res.Header.Get("Content-Length"))
}

// TestFileHandler_GetInfo_NoRangeRevision_LegacyUnchanged：不带 rangeRevision 的旧请求行为不变：
// service 不打开文件（file=nil），Handler 自己按 savePath 打开；原 ETag、原 Cache-Control、200。
func TestFileHandler_GetInfo_NoRangeRevision_LegacyUnchanged(t *testing.T) {
	fixture := writeFileBytesFixture(t, []byte("0123456789abcdef"))

	fileSvc := new(svcmocks.MockFileService)
	fileSvc.On("GetContentInfo", mock.Anything, int64(1), mock.Anything).
		Return(fixture, "application/octet-stream", int64(1700000000000), "rawhash", "blob.bin", "revX", nil, nil)

	h := newRangeTestHandler(t, fileSvc)
	res := doGetRange(t, h, "/api/file?vault=v&path=blob.bin", nil)

	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "rawhash", res.Header.Get("ETag"), "legacy request must keep the original content-hash ETag")
	assert.Equal(t, "private, max-age=31536000, must-revalidate", res.Header.Get("Cache-Control"),
		"legacy request must keep the original private Cache-Control (Obsidian cloud preview relies on it)")
	assert.NotContains(t, res.Header.Get("ETag"), "fns-rev-")
}

// TestFileHandler_GetInfo_RangeRevision_OpenFailureAfterCheck：版本核对通过但 service 开文件失败
// （文件在磁盘上丢失）→ 404，而不是 412 或 500。
func TestFileHandler_GetInfo_RangeRevision_OpenFailureAfterCheck(t *testing.T) {
	fileSvc := new(svcmocks.MockFileService)
	fileSvc.On("GetContentInfo", mock.Anything, int64(1), mock.Anything).
		Return("", "", int64(0), "", "", "", nil, os.ErrNotExist)

	h := newRangeTestHandler(t, fileSvc)
	res := doGetRange(t, h, "/api/file?vault=v&path=blob.bin&rangeRevision=x", nil)

	require.Equal(t, http.StatusNotFound, res.StatusCode,
		"a file that vanished between check and open must be 404, not 412")
}

// TestFileHandler_GetInfo_RangeRevision_InvalidParamsNoStore：带 rangeRevision 但缺少必填参数
// （path）时，参数校验失败的 JSON 应答也必须 no-store。校验失败发生在绑定阶段，params 可能
// 未填充，所以 Handler 必须依据原始 query 判定——本用例即固定这一点。
func TestFileHandler_GetInfo_RangeRevision_InvalidParamsNoStore(t *testing.T) {
	fileSvc := new(svcmocks.MockFileService)
	h := newRangeTestHandler(t, fileSvc)

	// 故意不带 path，触发 binding:"required" 失败
	res := doGetRangeWithTranslator(t, h, "/api/file?vault=v&rangeRevision=0123456789abcdef0123456789abcdef")

	require.Equal(t, http.StatusOK, res.StatusCode, "business validation errors are HTTP 200 + JSON")
	assert.Equal(t, "no-store", res.Header.Get("Cache-Control"),
		"a range-pinned request must be no-store even when parameter validation fails")
	fileSvc.AssertNotCalled(t, "GetContentInfo", mock.Anything, mock.Anything, mock.Anything)
}

// TestFileHandler_GetInfo_RangeRevision_GenericErrorNoStore：带 rangeRevision 时 service 返回一般
// 错误（非 412、非文件丢失），走 code.Failed 的 JSON 应答，同样必须 no-store。
func TestFileHandler_GetInfo_RangeRevision_GenericErrorNoStore(t *testing.T) {
	fileSvc := new(svcmocks.MockFileService)
	fileSvc.On("GetContentInfo", mock.Anything, int64(1), mock.Anything).
		Return("", "", int64(0), "", "", "", nil, errors.New("db connection reset"))

	h := newRangeTestHandler(t, fileSvc)
	res := doGetRange(t, h, "/api/file?vault=v&path=blob.bin&rangeRevision=rev", nil)

	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "no-store", res.Header.Get("Cache-Control"),
		"a range-pinned request must be no-store on the generic-error path too")
}

// TestFileHandler_GetInfo_RangeRevision_ServeContent416NoStore：Range 超出文件长度时，
// http.ServeContent 自己写出 416 并直接写 header——这条路径不经过 Handler 的任何分支，
// 必须靠入口统一设置的 no-store 覆盖。
func TestFileHandler_GetInfo_RangeRevision_ServeContent416NoStore(t *testing.T) {
	fixture := writeFileBytesFixture(t, []byte("0123456789abcdef")) // 16 字节
	rev := "0123456789abcdef0123456789abcdef"

	fileSvc := new(svcmocks.MockFileService)
	mockRangeReady(fileSvc, fixture, rev, openFixture(t, fixture))

	h := newRangeTestHandler(t, fileSvc)
	res := doGetRange(t, h, "/api/file?vault=v&path=blob.bin&rangeRevision="+rev, map[string]string{
		"Range": "bytes=100-200", // 完全超出 16 字节
	})

	require.Equal(t, http.StatusRequestedRangeNotSatisfiable, res.StatusCode, "ServeContent must answer 416 itself")
	assert.Equal(t, "bytes */16", res.Header.Get("Content-Range"))
	assert.Equal(t, "no-store", res.Header.Get("Cache-Control"),
		"the 416 written by ServeContent must inherit the no-store set at entry")
}

// TestFileHandler_GetInfo_NoRangeRevision_InvalidParamsNoNoStore：对照——不带 rangeRevision 的旧请求
// 在参数校验失败时不加 no-store，保持原行为。
func TestFileHandler_GetInfo_NoRangeRevision_InvalidParamsNoNoStore(t *testing.T) {
	fileSvc := new(svcmocks.MockFileService)
	h := newRangeTestHandler(t, fileSvc)

	res := doGetRangeWithTranslator(t, h, "/api/file?vault=v") // 缺 path

	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Empty(t, res.Header.Get("Cache-Control"),
		"legacy validation failure must not gain a Cache-Control header")
}
