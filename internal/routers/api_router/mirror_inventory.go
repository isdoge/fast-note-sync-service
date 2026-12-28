package api_router

import (
	"errors"
	"fmt"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
)

// errMirrorMissingRevision rejects a manifest whose rows were not migrated to
// carry a real revision token. Emitting a partial or timestamp-based manifest
// could make clients treat unconfirmed server state as a safe delete baseline.
// errMirrorMissingRevision 拒绝存在未迁移真实 revision 行的清单，避免客户端
// 把未确认的服务端状态当作安全的删除基线。
var errMirrorMissingRevision = errors.New("inventory row missing revision")

// parseMirrorQuery validates the optional mirror inventory query parameters.
// parseMirrorQuery 校验可选的镜像清单查询参数。
func parseMirrorQuery(c *gin.Context) (bucketMask uint64, filterBuckets, includeDeleted bool, err error) {
	bucketMask, filterBuckets, bucketErr := parseMirrorBuckets(c.Query("buckets"))
	if bucketErr != nil {
		return 0, false, false, fmt.Errorf("invalid buckets parameter")
	}
	includeDeleted, deletedErr := parseMirrorIncludeDeleted(c.Query("includeDeleted"))
	if deletedErr != nil {
		return 0, false, false, fmt.Errorf("invalid includeDeleted parameter")
	}
	return bucketMask, filterBuckets, includeDeleted, nil
}

// mirrorPathIncluded reports whether a path belongs to the requested bucket mask.
// mirrorPathIncluded 判断路径是否属于请求的桶位集合。
func mirrorPathIncluded(path string, bucketMask uint64, filterBuckets bool) bool {
	if !filterBuckets {
		return true
	}
	bucket := mirrorPathBucket(path)
	return bucketMask&(uint64(1)<<uint(bucket)) != 0
}

// mirrorInventoryLastTime is passed to the incremental list queries, whose DAO
// filter is updated_timestamp > lastTime. Using -1 includes legacy rows stuck at
// updated_timestamp = 0, so a full mirror inventory is never silently incomplete.
// mirrorInventoryLastTime 传给增量列表查询；其 DAO 过滤条件是 updated_timestamp > lastTime。
// 传 -1 可纳入 updated_timestamp = 0 的旧数据，保证全量镜像清单不会悄悄漏项。
const mirrorInventoryLastTime int64 = -1

// mirrorData builds the standard mirror inventory response payload.
// mirrorData 构造标准镜像清单响应载荷。
func mirrorData(vault, kind string, includeDeleted bool, items []gin.H) gin.H {
	data := gin.H{
		"mirror": 1,
		"vault":  vault,
		"kind":   kind,
		"items":  items,
	}
	if includeDeleted {
		data["includeDeleted"] = true
	}
	return data
}

// mirrorItem builders reject rows without a real server revision. A timestamp is
// not a confirmed version token, and a manifest carrying a fake revision would let
// clients treat unconfirmed server state as a safe baseline.
// mirrorItem 构造器拒绝缺少真实服务端版本令牌的行；时间戳不是已确认版本，
// 清单里塞入伪造 revision 会让客户端把未确认状态当成安全基线。
func mirrorNoteItem(row *dto.NoteDTO) (gin.H, bool) {
	if row == nil || row.Revision == "" {
		return nil, false
	}
	item := gin.H{
		"path":        row.Path,
		"revision":    row.Revision,
		"contentHash": row.ContentHash,
		"size":        row.Size,
	}
	if row.Action == "delete" {
		item["deleted"] = true
	}
	return item, true
}

func mirrorFileItem(row *dto.FileDTO) (gin.H, bool) {
	if row == nil || row.Revision == "" {
		return nil, false
	}
	item := gin.H{
		"path":        row.Path,
		"revision":    row.Revision,
		"contentHash": row.ContentHash,
		"size":        row.Size,
	}
	if row.Action == "delete" {
		item["deleted"] = true
	}
	return item, true
}

func mirrorFolderItem(row *dto.FolderDTO) (gin.H, bool) {
	if row == nil || row.Revision == "" {
		return nil, false
	}
	item := gin.H{
		"path":     row.Path,
		"revision": row.Revision,
	}
	if row.Action == "delete" {
		item["deleted"] = true
	}
	return item, true
}
