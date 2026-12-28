package api_router

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestDetectLimits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cores int
		files map[string]string
		want  resourceHints
	}{
		{"no cgroup limits", 4, map[string]string{}, resourceHints{}},
		{"single core and low meminfo", 1, map[string]string{"/proc/meminfo": "MemTotal: 510000 kB"}, resourceHints{CPULimited: true, MemoryLimited: true}},
		{"cgroup v2 cpu and memory at limit", 4, map[string]string{
			"/sys/fs/cgroup/cpu.max":    "50000 100000",
			"/sys/fs/cgroup/memory.max": "536870912",
		}, resourceHints{CPULimited: true, MemoryLimited: true}},
		{"cgroup v2 unlimited", 4, map[string]string{
			"/sys/fs/cgroup/cpu.max":    "max 100000",
			"/sys/fs/cgroup/memory.max": "max",
		}, resourceHints{}},
		{"just above thresholds", 4, map[string]string{
			"/sys/fs/cgroup/cpu.max":    "50001 100000",
			"/sys/fs/cgroup/memory.max": "536870913",
		}, resourceHints{}},
		{"cgroup v1 fallback", 4, map[string]string{
			"/sys/fs/cgroup/cpu/cpu.cfs_quota_us":         "25000",
			"/sys/fs/cgroup/cpu/cpu.cfs_period_us":        "100000",
			"/sys/fs/cgroup/memory/memory.limit_in_bytes": "469762048",
		}, resourceHints{CPULimited: true, MemoryLimited: true}},
		{"cgroup v2 process subpath limits", 4, map[string]string{
			"/proc/self/cgroup": "0::/kubepods.slice/pod123/container\n",
			"/sys/fs/cgroup/kubepods.slice/pod123/container/cpu.max":    "25000 100000",
			"/sys/fs/cgroup/kubepods.slice/pod123/container/memory.max": "268435456",
		}, resourceHints{CPULimited: true, MemoryLimited: true}},
		{"cgroup v2 subpath inherits ancestor limits", 4, map[string]string{
			"/proc/self/cgroup":                      "0::/kubepods/pod/child\n",
			"/sys/fs/cgroup/kubepods/pod/cpu.max":    "50000 100000",
			"/sys/fs/cgroup/kubepods/pod/memory.max": "536870912",
		}, resourceHints{CPULimited: true, MemoryLimited: true}},
		{"cgroup v1 controller subpaths", 4, map[string]string{
			"/proc/self/cgroup": "12:memory:/docker/abc\n4:cpu,cpuacct:/docker/abc\n",
			"/sys/fs/cgroup/cpu/docker/abc/cpu.cfs_quota_us":         "25000",
			"/sys/fs/cgroup/cpu/docker/abc/cpu.cfs_period_us":        "100000",
			"/sys/fs/cgroup/memory/docker/abc/memory.limit_in_bytes": "268435456",
		}, resourceHints{CPULimited: true, MemoryLimited: true}},
		{"cgroup v1 subpath inherits root period and limit", 4, map[string]string{
			"/proc/self/cgroup":                              "4:cpu,cpuacct:/docker/abc\n3:memory:/docker/abc\n",
			"/sys/fs/cgroup/cpu/cpu.cfs_period_us":           "100000",
			"/sys/fs/cgroup/cpu/docker/abc/cpu.cfs_quota_us": "25000",
			"/sys/fs/cgroup/memory/memory.limit_in_bytes":    "268435456",
		}, resourceHints{CPULimited: true, MemoryLimited: true}},
		{"MemTotal not first line", 4, map[string]string{
			"/proc/meminfo": "MemFree: 128 kB\nMemAvailable: 512 kB\nMemTotal: 400000 kB\nHugePages_Total: 0\n",
		}, resourceHints{MemoryLimited: true}},
		{"MemTotal with wrong unit ignored", 4, map[string]string{
			"/proc/meminfo": "MemFree: 128 kB\nMemTotal: 400000 MB\n",
		}, resourceHints{}},
		{"malformed cgroup and meminfo lines ignored", 4, map[string]string{
			"/proc/self/cgroup": "garbage\n0::not-a-v2-entry\n",
			"/proc/meminfo":     "MemTotal:\nMemTotal: 400000 kB\n",
		}, resourceHints{MemoryLimited: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := detectLimits(tc.cores, func(path string) string { return tc.files[path] })
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestHealthHandler_ResourceHintsExposesOnlyBooleans(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	handler := NewHealthHandler(app.NewTestApp(nil, db))
	c, w := newHealthTestContext()

	handler.Check(c)

	assert.Equal(t, http.StatusOK, w.Code)
	assertResponseCode(t, w, code.Success.Code())
	var body struct {
		Data struct {
			ResourceHints map[string]interface{} `json:"resourceHints"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Data.ResourceHints, 2, "resourceHints must only expose the two flags")
	_, cpuOK := body.Data.ResourceHints["cpuLimited"].(bool)
	_, memOK := body.Data.ResourceHints["memoryLimited"].(bool)
	assert.True(t, cpuOK, "cpuLimited must be a boolean")
	assert.True(t, memOK, "memoryLimited must be a boolean")
}
