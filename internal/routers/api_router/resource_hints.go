package api_router

import (
	"os"
	pathpkg "path"
	"runtime"
	"strconv"
	"strings"
)

// Report advisory flags only. Never expose machine inventory through public health.
// 只上报建议性布尔标志，绝不通过公开健康检查暴露机器明细。
type resourceHints struct {
	CPULimited    bool `json:"cpuLimited"`
	MemoryLimited bool `json:"memoryLimited"`
}

func currentResourceHints() resourceHints {
	cores := runtime.NumCPU()
	if runtime.GOOS != "linux" {
		return resourceHints{CPULimited: cores == 1}
	}
	return detectLimits(cores, func(path string) string { b, _ := os.ReadFile(path); return string(b) })
}

// cgroupSubpath normalizes a relative cgroup path from /proc/self/cgroup.
func cgroupSubpath(rel string) string {
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "/" {
		return ""
	}
	cleaned := pathpkg.Clean("/" + rel)
	if cleaned == "/" {
		return ""
	}
	return strings.TrimPrefix(cleaned, "/")
}

// cgroupDirCandidates returns the process cgroup subpath directory followed by
// its ancestors down to baseDir, so a limit attached at any hierarchy level is
// still observed. Duplicate entries are omitted.
func cgroupDirCandidates(baseDir, rel string) []string {
	sub := cgroupSubpath(rel)
	if sub == "" {
		return []string{baseDir}
	}
	parts := strings.Split(sub, "/")
	dirs := make([]string, 0, len(parts)+1)
	for i := len(parts); i >= 1; i-- {
		dirs = append(dirs, baseDir+"/"+strings.Join(parts[:i], "/"))
	}
	dirs = append(dirs, baseDir)
	return dirs
}

func detectLimits(cores int, read func(string) string) resourceHints {
	hints := resourceHints{CPULimited: cores == 1}
	if read == nil {
		read = func(string) string { return "" }
	}
	number := func(s string) int64 {
		v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err != nil {
			return 0
		}
		return v
	}

	var v2Rel string
	var cpuV1Rel, memoryV1Rel string
	var haveCPUv1, haveMemoryV1 bool
	for _, line := range strings.Split(read("/proc/self/cgroup"), "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(parts) != 3 {
			continue
		}
		if parts[0] == "0" && parts[1] == "" {
			v2Rel = parts[2]
			continue
		}
		for _, controller := range strings.Split(parts[1], ",") {
			switch controller {
			case "cpu", "cpuacct":
				if !haveCPUv1 {
					cpuV1Rel = parts[2]
					haveCPUv1 = true
				}
			case "memory":
				if !haveMemoryV1 {
					memoryV1Rel = parts[2]
					haveMemoryV1 = true
				}
			}
		}
	}

	const cgroupRoot = "/sys/fs/cgroup"

	// cgroup v2: cpu.max and memory.max under the process cgroup subpath.
	cpuV2Seen := false
	for _, dir := range cgroupDirCandidates(cgroupRoot, v2Rel) {
		text := read(dir + "/cpu.max")
		if text == "" {
			continue
		}
		cpuV2Seen = true
		if fields := strings.Fields(text); len(fields) == 2 {
			if q, p := number(fields[0]), number(fields[1]); q > 0 && p > 0 && q <= p/2 {
				hints.CPULimited = true
			}
		}
	}
	memoryV2Seen := false
	for _, dir := range cgroupDirCandidates(cgroupRoot, v2Rel) {
		text := read(dir + "/memory.max")
		if text == "" {
			continue
		}
		memoryV2Seen = true
		if n := number(text); n > 0 && n <= 512<<20 {
			hints.MemoryLimited = true
		}
	}

	// cgroup v1: controller mounts under /sys/fs/cgroup/<controller>/<subpath>.
	if !cpuV2Seen {
		base := cgroupRoot + "/cpu"
		for _, dir := range cgroupDirCandidates(base, cpuV1Rel) {
			quota := read(dir + "/cpu.cfs_quota_us")
			if quota == "" {
				continue
			}
			period := read(dir + "/cpu.cfs_period_us")
			if period == "" {
				period = read(base + "/cpu.cfs_period_us")
			}
			if q, p := number(quota), number(period); q > 0 && p > 0 && q <= p/2 {
				hints.CPULimited = true
			}
		}
	}
	if !memoryV2Seen {
		base := cgroupRoot + "/memory"
		for _, dir := range cgroupDirCandidates(base, memoryV1Rel) {
			text := read(dir + "/memory.limit_in_bytes")
			if text == "" {
				continue
			}
			if n := number(text); n > 0 && n <= 512<<20 {
				hints.MemoryLimited = true
			}
		}
	}

	// /proc/meminfo: MemTotal is not guaranteed to be the first line; parse every
	// line individually and ignore malformed fragments until a valid kB value.
	for _, line := range strings.Split(read("/proc/meminfo"), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "MemTotal:" {
			continue
		}
		if len(fields) < 3 || fields[2] != "kB" {
			continue
		}
		if n := number(fields[1]); n > 0 && n <= 512<<10 {
			hints.MemoryLimited = true
		}
		break
	}
	return hints
}
