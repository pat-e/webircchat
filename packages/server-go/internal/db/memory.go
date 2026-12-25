package db

import (
	"os"
	"strconv"
	"strings"
)

const (
	defaultCacheMB = 128
	maxCacheMB     = 256
	minCacheMB     = 16
)

// memory returns the total and available bytes of RAM, within the limit of the
// container if it has one. Both are zero if unknown.
func memory() (total, available uint64) {
	data, _ := os.ReadFile("/proc/meminfo")
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		kb, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			total = kb << 10
		case "MemAvailable:":
			available = kb << 10
		}
	}
	for _, path := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		data, _ := os.ReadFile(path)
		if limit, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64); err == nil {
			total, available = min(total, limit), min(available, limit)
		}
	}
	return total, available
}

// writerCache returns the page cache of the writer in MB. Zero selects the
// default, or an eighth of the RAM on hosts with less than 1 GB. The default
// holds the pages that ingestion keeps changing. A larger cache mostly repeats
// what the page cache of the kernel already has.
func writerCache(configured int, total uint64) int {
	if configured == 0 {
		configured = defaultCacheMB
		if total > 0 {
			configured = int(min(total>>23, defaultCacheMB))
		}
	}
	return max(minCacheMB, min(configured, maxCacheMB))
}
