// Package memlimit derives the Go runtime memory limit (GOMEMLIMIT) from
// the memory available to the process (TS-DnsOverloadProtection § 4).
//
// The limit is 80 % of the smaller of the cgroup memory limit and
// MemTotal. Each source is an upper bound of the memory the process can
// use, so the result can only be too high, never too low. The other 20 %
// is left for memory the Go runtime does not manage (bbolt's mmap, Raft
// log files in the page cache).
package memlimit

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Sources of a Setting.
const (
	SourceCgroup      = "cgroup"
	SourceMeminfo     = "meminfo"
	SourceEnvironment = "GOMEMLIMIT"
)

// Setting is the memory limit in effect after Configure.
type Setting struct {
	Bytes  int64  // 0 when no limit was set
	Source string // SourceCgroup, SourceMeminfo, SourceEnvironment, or "" when no limit was set
}

// String completes the startup log line "GOMEMLIMIT %s".
func (s Setting) String() string {
	if s.Bytes == math.MaxInt64 {
		// The runtime's "no limit", e.g. GOMEMLIMIT=off.
		return "off (no limit, set by the GOMEMLIMIT environment variable)"
	}
	mib := s.Bytes >> 20
	switch s.Source {
	case SourceCgroup:
		return fmt.Sprintf("%d bytes (%d MiB, 80 %% of the cgroup memory limit)", s.Bytes, mib)
	case SourceMeminfo:
		return fmt.Sprintf("%d bytes (%d MiB, 80 %% of MemTotal)", s.Bytes, mib)
	case SourceEnvironment:
		return fmt.Sprintf("%d bytes (%d MiB, set by the GOMEMLIMIT environment variable)", s.Bytes, mib)
	}
	return "not set (no memory limit found)"
}

// Configure sets the memory limit through setLimit (debug.SetMemoryLimit)
// to 80 % of what Detect finds under root, unless getenv("GOMEMLIMIT") is
// set: the runtime has then already applied the operator's value, which
// is kept and reported. When Detect finds nothing, the limit is not set.
func Configure(root string, getenv func(string) string, setLimit func(int64) int64) Setting {
	if getenv("GOMEMLIMIT") != "" {
		return Setting{Bytes: setLimit(-1), Source: SourceEnvironment}
	}
	total, source := Detect(root)
	if total <= 0 {
		return Setting{}
	}
	// total × 8 / 10 without overflow for a cgroup v1 "unlimited" value.
	limit := total/10*8 + total%10*8/10
	setLimit(limit)
	return Setting{Bytes: limit, Source: source}
}

// Detect returns the memory available to the process and where it comes
// from: the smaller of the smallest cgroup memory limit on the path from
// the process cgroup to the root of its cgroup namespace, and MemTotal
// from /proc/meminfo. root is the file system root, "/" outside tests.
// When the two are equal, the source is SourceMeminfo. It returns 0 and
// "" when neither can be read.
func Detect(root string) (int64, string) {
	cg := cgroupLimit(root)
	mem := int64(0)
	if b, err := os.ReadFile(filepath.Join(root, "proc/meminfo")); err == nil {
		mem = parseMemTotal(string(b))
	}
	switch {
	case cg > 0 && (mem == 0 || cg < mem):
		return cg, SourceCgroup
	case mem > 0:
		return mem, SourceMeminfo
	}
	return 0, ""
}

// cgroupLimit returns the smallest numeric cgroup memory limit on the
// paths listed in /proc/self/cgroup, for cgroup v2 ("0::<path>") and
// for the v1 memory controller, or 0 when there is none.
//
// The paths are relative to the root of the cgroup namespace, which is
// where /sys/fs/cgroup is mounted. Without a cgroup namespace (a v1
// container sharing the host's), the path is the host's and does not
// exist under the mount; the levels that do not exist are skipped, so
// the mount root, which is the container's cgroup, is still read.
func cgroupLimit(root string) int64 {
	b, err := os.ReadFile(filepath.Join(root, "proc/self/cgroup"))
	if err != nil {
		return 0
	}
	var smallest int64
	for _, line := range strings.Split(string(b), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		var mount, file string
		switch {
		case parts[0] == "0" && parts[1] == "":
			mount, file = "sys/fs/cgroup", "memory.max"
		case hasController(parts[1], "memory"):
			mount, file = "sys/fs/cgroup/memory", "memory.limit_in_bytes"
		default:
			continue
		}
		if v := smallestOnPath(filepath.Join(root, mount), parts[2], file); v > 0 && (smallest == 0 || v < smallest) {
			smallest = v
		}
	}
	return smallest
}

func hasController(list, name string) bool {
	for _, c := range strings.Split(list, ",") {
		if c == name {
			return true
		}
	}
	return false
}

// smallestOnPath reads file in mount/path and in each parent directory up
// to mount, and returns the smallest numeric value, or 0.
func smallestOnPath(mount, path, file string) int64 {
	var smallest int64
	dir := filepath.Join(mount, filepath.Clean("/"+path))
	for {
		if b, err := os.ReadFile(filepath.Join(dir, file)); err == nil {
			if v := parseLimit(string(b)); v > 0 && (smallest == 0 || v < smallest) {
				smallest = v
			}
		}
		if dir == mount {
			return smallest
		}
		dir = filepath.Dir(dir)
	}
}

// parseLimit parses a cgroup memory limit. "max" (cgroup v2 without a
// limit) and anything that is not a positive number give 0. cgroup v1
// shows "unlimited" as a very large number, which is returned as is: the
// minimum with MemTotal discards it.
func parseLimit(s string) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

// parseMemTotal returns MemTotal from the content of /proc/meminfo in
// bytes, or 0.
func parseMemTotal(s string) int64 {
	for _, line := range strings.Split(s, "\n") {
		rest, ok := strings.CutPrefix(line, "MemTotal:")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) != 2 || f[1] != "kB" {
			return 0
		}
		kb, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil || kb <= 0 {
			return 0
		}
		return kb * 1024
	}
	return 0
}
