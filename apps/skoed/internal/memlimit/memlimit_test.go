package memlimit

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

// fakeRoot builds a file tree under a temporary directory from a map of
// paths relative to the root to file contents.
func fakeRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, content := range files {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const (
	gib     = int64(1) << 30
	meminfo = "MemTotal:        4194304 kB\nMemFree:         1000000 kB\n" // 4 GiB
)

func TestDetect(t *testing.T) {
	tests := []struct {
		name       string
		files      map[string]string
		wantBytes  int64
		wantSource string
	}{
		{
			name: "cgroup v2 limit below MemTotal",
			files: map[string]string{
				"proc/self/cgroup": "0::/system.slice/skoed.service\n",
				"sys/fs/cgroup/system.slice/skoed.service/memory.max": "1073741824\n",
				"proc/meminfo": meminfo,
			},
			wantBytes: gib, wantSource: SourceCgroup,
		},
		{
			name: "cgroup v2 max everywhere: MemTotal",
			files: map[string]string{
				"proc/self/cgroup": "0::/system.slice/skoed.service\n",
				"sys/fs/cgroup/system.slice/skoed.service/memory.max": "max\n",
				"sys/fs/cgroup/system.slice/memory.max":               "max\n",
				"proc/meminfo":                                        meminfo,
			},
			wantBytes: 4 * gib, wantSource: SourceMeminfo,
		},
		{
			name: "cgroup v2 smallest limit on the way to the namespace root",
			files: map[string]string{
				"proc/self/cgroup":               "0::/a/b/c\n",
				"sys/fs/cgroup/a/b/c/memory.max": "max\n",
				"sys/fs/cgroup/a/b/memory.max":   "3221225472\n", // 3 GiB
				"sys/fs/cgroup/a/memory.max":     "2147483648\n", // 2 GiB
				"proc/meminfo":                   meminfo,
			},
			wantBytes: 2 * gib, wantSource: SourceCgroup,
		},
		{
			name: "cgroup v2 at the namespace root (path /)",
			files: map[string]string{
				"proc/self/cgroup":         "0::/\n",
				"sys/fs/cgroup/memory.max": "536870912\n",
				"proc/meminfo":             meminfo,
			},
			wantBytes: gib / 2, wantSource: SourceCgroup,
		},
		{
			name: "cgroup v1 limit",
			files: map[string]string{
				"proc/self/cgroup": "12:cpu,cpuacct:/lxc\n4:memory:/docker/abc\n1:name=systemd:/docker/abc\n",
				"sys/fs/cgroup/memory/docker/abc/memory.limit_in_bytes": "1073741824\n",
				"proc/meminfo": meminfo,
			},
			wantBytes: gib, wantSource: SourceCgroup,
		},
		{
			name: "cgroup v1 unlimited is discarded by the minimum",
			files: map[string]string{
				"proc/self/cgroup": "4:memory:/docker/abc\n",
				"sys/fs/cgroup/memory/docker/abc/memory.limit_in_bytes": "9223372036854771712\n",
				"proc/meminfo": meminfo,
			},
			wantBytes: 4 * gib, wantSource: SourceMeminfo,
		},
		{
			name: "cgroup v1 path of the host namespace: missing levels are skipped",
			files: map[string]string{
				"proc/self/cgroup": "4:memory:/docker/abc\n",
				// Without a cgroup namespace, the container sees its own
				// cgroup mounted at the hierarchy root.
				"sys/fs/cgroup/memory/memory.limit_in_bytes": "1073741824\n",
				"proc/meminfo": meminfo,
			},
			wantBytes: gib, wantSource: SourceCgroup,
		},
		{
			name: "Proxmox LXC: limit above the namespace root, lxcfs MemTotal",
			files: map[string]string{
				"proc/self/cgroup": "0::/system.slice/skoed.service\n",
				"sys/fs/cgroup/system.slice/skoed.service/memory.max": "max\n",
				"sys/fs/cgroup/system.slice/memory.max":               "max\n",
				"proc/meminfo":                                        "MemTotal:        2097152 kB\n",
			},
			wantBytes: 2 * gib, wantSource: SourceMeminfo,
		},
		{
			name: "no cgroup files: MemTotal",
			files: map[string]string{
				"proc/meminfo": meminfo,
			},
			wantBytes: 4 * gib, wantSource: SourceMeminfo,
		},
		{
			name: "cgroup limit equal to MemTotal: MemTotal",
			files: map[string]string{
				"proc/self/cgroup":         "0::/\n",
				"sys/fs/cgroup/memory.max": "4294967296\n",
				"proc/meminfo":             meminfo,
			},
			wantBytes: 4 * gib, wantSource: SourceMeminfo,
		},
		{
			name: "cgroup limit and no meminfo",
			files: map[string]string{
				"proc/self/cgroup":         "0::/\n",
				"sys/fs/cgroup/memory.max": "1073741824\n",
			},
			wantBytes: gib, wantSource: SourceCgroup,
		},
		{
			name:       "nothing readable",
			files:      map[string]string{},
			wantBytes:  0,
			wantSource: "",
		},
		{
			name: "unparseable values are ignored",
			files: map[string]string{
				"proc/self/cgroup":         "0::/\n",
				"sys/fs/cgroup/memory.max": "lots\n",
				"proc/meminfo":             "MemTotal: many kB\n",
			},
			wantBytes:  0,
			wantSource: "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := fakeRoot(t, tc.files)
			gotBytes, gotSource := Detect(root)
			if gotBytes != tc.wantBytes || gotSource != tc.wantSource {
				t.Errorf("Detect = (%d, %q), want (%d, %q)", gotBytes, gotSource, tc.wantBytes, tc.wantSource)
			}
		})
	}
}

func TestParseMemTotal(t *testing.T) {
	tests := []struct {
		in   string
		want int64
	}{
		{"MemTotal:       16326656 kB\n", 16326656 * 1024},
		{"MemFree: 1 kB\nMemTotal: 2 kB\n", 2048},
		{"MemFree: 1 kB\n", 0},
		{"MemTotal: x kB\n", 0},
		{"", 0},
	}
	for _, tc := range tests {
		if got := parseMemTotal(tc.in); got != tc.want {
			t.Errorf("parseMemTotal(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestParseLimit(t *testing.T) {
	tests := []struct {
		in   string
		want int64
	}{
		{"max\n", 0},
		{"1073741824\n", gib},
		{"9223372036854771712\n", 9223372036854771712},
		{"0\n", 0},
		{"-1\n", 0},
		{"", 0},
		{"abc", 0},
	}
	for _, tc := range tests {
		if got := parseLimit(tc.in); got != tc.want {
			t.Errorf("parseLimit(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// recorder stands in for debug.SetMemoryLimit.
type recorder struct {
	current int64
	set     []int64
}

func (r *recorder) setLimit(v int64) int64 {
	prev := r.current
	if v >= 0 {
		r.set = append(r.set, v)
		r.current = v
	}
	return prev
}

func TestConfigure(t *testing.T) {
	root := fakeRoot(t, map[string]string{
		"proc/self/cgroup":         "0::/\n",
		"sys/fs/cgroup/memory.max": "1073741824\n",
		"proc/meminfo":             meminfo,
	})

	t.Run("80 % of the smaller source", func(t *testing.T) {
		r := &recorder{current: 1<<63 - 1}
		got := Configure(root, func(string) string { return "" }, r.setLimit)
		want := gib * 8 / 10
		if len(r.set) != 1 || r.set[0] != want {
			t.Fatalf("SetMemoryLimit calls = %v, want [%d]", r.set, want)
		}
		if got.Bytes != want || got.Source != SourceCgroup {
			t.Errorf("Configure = %+v, want {%d %s}", got, want, SourceCgroup)
		}
	})

	t.Run("operator GOMEMLIMIT is left untouched", func(t *testing.T) {
		r := &recorder{current: 512 << 20}
		env := func(k string) string {
			if k == "GOMEMLIMIT" {
				return "512MiB"
			}
			return ""
		}
		got := Configure(root, env, r.setLimit)
		if len(r.set) != 0 {
			t.Fatalf("SetMemoryLimit called with %v; want no change", r.set)
		}
		if got.Bytes != 512<<20 || got.Source != SourceEnvironment {
			t.Errorf("Configure = %+v, want {%d %s}", got, int64(512<<20), SourceEnvironment)
		}
	})

	t.Run("operator GOMEMLIMIT=off is reported as off", func(t *testing.T) {
		r := &recorder{current: math.MaxInt64}
		env := func(k string) string {
			if k == "GOMEMLIMIT" {
				return "off"
			}
			return ""
		}
		got := Configure(root, env, r.setLimit)
		if len(r.set) != 0 {
			t.Fatalf("SetMemoryLimit called with %v; want no change", r.set)
		}
		want := "off (no limit, set by the GOMEMLIMIT environment variable)"
		if got.String() != want {
			t.Errorf("Configure().String() = %q, want %q", got.String(), want)
		}
	})

	t.Run("nothing readable: limit not set", func(t *testing.T) {
		r := &recorder{current: 1<<63 - 1}
		got := Configure(t.TempDir(), func(string) string { return "" }, r.setLimit)
		if len(r.set) != 0 {
			t.Fatalf("SetMemoryLimit called with %v; want no change", r.set)
		}
		if got.Source != "" || got.Bytes != 0 {
			t.Errorf("Configure = %+v, want zero Setting", got)
		}
	})
}

func TestSettingString(t *testing.T) {
	tests := []struct {
		s    Setting
		want string
	}{
		{Setting{Bytes: 858993459, Source: SourceCgroup}, "858993459 bytes (819 MiB, 80 % of the cgroup memory limit)"},
		{Setting{Bytes: 3435973836, Source: SourceMeminfo}, "3435973836 bytes (3276 MiB, 80 % of MemTotal)"},
		{Setting{Bytes: 536870912, Source: SourceEnvironment}, "536870912 bytes (512 MiB, set by the GOMEMLIMIT environment variable)"},
		{Setting{Bytes: math.MaxInt64, Source: SourceEnvironment}, "off (no limit, set by the GOMEMLIMIT environment variable)"},
		{Setting{}, "not set (no memory limit found)"},
	}
	for _, tc := range tests {
		if got := tc.s.String(); got != tc.want {
			t.Errorf("String() = %q, want %q", got, tc.want)
		}
	}
}
