package util

import "unicode/utf16"

// MirrorPathBucket computes the 64-bucket FNV-1a shard ID matching the client's
// FileHashManager.bucket(path), iterating UTF-16 code units identically to JS charCodeAt.
// MirrorPathBucket 计算客户端 FileHashManager.bucket(path) 一致的 64 桶 FNV-1a 分片 ID，
// 按 UTF-16 码元迭代，与 JS charCodeAt 保持一致。
func MirrorPathBucket(path string) int {
	var n uint32 = 2166136261
	for _, ch := range utf16.Encode([]rune(path)) {
		n = (n ^ uint32(ch)) * 16777619
	}
	return int((n ^ (n >> 16)) & 63)
}
