package api_router

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMirrorPathBucket_MatchesJSFNV1aUTF16(t *testing.T) {
	// Ground-truth outputs computed with JS FileHashManager.bucket(path) via Node.js.
	cases := []struct {
		path   string
		bucket int
	}{
		{"", 25},
		{"a.md", 11},
		{"notes/hello.md", 10},
		{"日记/测试.md", 50},
		{"📝/😀-note.md", 13},
		{"folder/👨‍👩‍👧‍👦/test.png", 49},
		{"assets/photo 2026.jpg", 28},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.bucket, mirrorPathBucket(tc.path), "bucket mismatch for path %q", tc.path)
	}
}

func TestParseMirrorBuckets(t *testing.T) {
	mask, filtered, err := parseMirrorBuckets("")
	require.NoError(t, err)
	assert.False(t, filtered)
	assert.Zero(t, mask)

	mask, filtered, err = parseMirrorBuckets("0, 13, 50, 63")
	require.NoError(t, err)
	assert.True(t, filtered)
	assert.Equal(t, uint64((1<<0)|(1<<13)|(1<<50)|(1<<63)), mask)

	for _, bad := range []string{" ", ",", "1,,2", "-1", "+1", "64", "999", "abc", "1,abc"} {
		_, _, err := parseMirrorBuckets(bad)
		assert.Error(t, err, "expected invalid buckets error for %q", bad)
	}
}

func TestParseMirrorIncludeDeleted(t *testing.T) {
	for _, raw := range []string{"", "0", "false"} {
		got, err := parseMirrorIncludeDeleted(raw)
		require.NoError(t, err, "value %q should be accepted", raw)
		assert.False(t, got)
	}
	for _, raw := range []string{"1", "true"} {
		got, err := parseMirrorIncludeDeleted(raw)
		require.NoError(t, err, "value %q should be accepted", raw)
		assert.True(t, got)
	}
	for _, bad := range []string{"yes", "TRUE", "2", " true"} {
		_, err := parseMirrorIncludeDeleted(bad)
		assert.Error(t, err, "expected invalid includeDeleted error for %q", bad)
	}
}

func TestMirrorPathIncluded(t *testing.T) {
	mask, filtered, err := parseMirrorBuckets("50,13")
	require.NoError(t, err)
	assert.True(t, filtered)
	assert.True(t, mirrorPathIncluded("日记/测试.md", mask, filtered))
	assert.True(t, mirrorPathIncluded("📝/😀-note.md", mask, filtered))
	assert.False(t, mirrorPathIncluded("notes/hello.md", mask, filtered))
	assert.True(t, mirrorPathIncluded("notes/hello.md", 0, false), "unfiltered request includes every path")
}
