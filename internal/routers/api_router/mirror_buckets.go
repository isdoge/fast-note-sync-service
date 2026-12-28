package api_router

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

func mirrorPathBucket(path string) int { return util.MirrorPathBucket(path) }

// parseMirrorBuckets parses an optional comma-separated list of bucket IDs in [0, 63].
// An empty raw string returns filtered=false so callers preserve full inventory behavior.
// parseMirrorBuckets 解析可选的逗号分隔桶 ID 列表（取值 0..63）。空字符串返回 filtered=false，
// 保持全量清单行为。
func parseMirrorBuckets(raw string) (mask uint64, filtered bool, err error) {
	if raw == "" {
		return 0, false, nil
	}
	parts := strings.Split(raw, ",")
	for _, part := range parts {
		s := strings.TrimSpace(part)
		if s == "" {
			return 0, false, fmt.Errorf("empty bucket id")
		}
		v, parseErr := strconv.ParseUint(s, 10, 8)
		if parseErr != nil || v >= 64 {
			return 0, false, fmt.Errorf("invalid bucket id %q", s)
		}
		mask |= 1 << v
	}
	return mask, true, nil
}

// parseMirrorIncludeDeleted parses the optional includeDeleted switch. Only the
// documented values are accepted so malformed requests cannot silently change the
// inventory semantics.
// parseMirrorIncludeDeleted 解析可选的 includeDeleted 开关；只接受约定取值，
// 避免畸形请求静默改变清单语义。
func parseMirrorIncludeDeleted(raw string) (bool, error) {
	switch raw {
	case "", "0", "false":
		return false, nil
	case "1", "true":
		return true, nil
	default:
		return false, fmt.Errorf("invalid includeDeleted value %q", raw)
	}
}
