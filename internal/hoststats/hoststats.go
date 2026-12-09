// Package hoststats describes a Docker host for the scheduler and the
// admin console: capacity, current usage, GPUs, OCI runtimes and cached
// images. Agents send it in their heartbeats; the manager collects it for
// its own Docker host the same way.
//
// It reads /proc and /sys, which show the whole host even from inside a
// container (without lxcfs), and statfs of the root file system, which in a
// container is the overlay on Docker's data root.
package hoststats

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"webtopui/internal/docker"
)

// Status is one snapshot of a host.
type Status struct {
	Hostname      string    `json:"hostname"`
	OS            string    `json:"os"`
	Arch          string    `json:"arch"`
	Kernel        string    `json:"kernel"`
	DockerVersion string    `json:"docker_version"`
	CPUs          int       `json:"cpus"`
	CPUUsage      float64   `json:"cpu_usage"` // 0..1 of all CPUs since the previous snapshot
	Load1         float64   `json:"load1"`
	MemTotal      int64     `json:"mem_total"`
	MemUsed       int64     `json:"mem_used"` // total - available
	DiskTotal     int64     `json:"disk_total"`
	DiskUsed      int64     `json:"disk_used"`
	GPUs          []GPU     `json:"gpus"`
	Runtimes      []string  `json:"runtimes"`
	Images        []string  `json:"images,omitempty"` // repo@digest references and image IDs present
	Containers    int       `json:"containers"`       // running containers
	CollectedAt   time.Time `json:"collected_at"`
}

// GPU is one GPU of the host.
type GPU struct {
	Kind   string `json:"kind"`   // dri | nvidia
	Device string `json:"device"` // /dev/dri/renderD128, or the NVIDIA index
	Vendor string `json:"vendor"` // intel | amd | nvidia | other
	PCI    string `json:"pci,omitempty"`
}

// Collector takes snapshots; it remembers the previous CPU counters.
type Collector struct {
	dc   *docker.Client
	root string // /proc and /sys prefix (tests)

	mu      sync.Mutex
	prevCPU cpuTimes
	images  []string
	imgAt   time.Time
}

// New makes a collector for the host whose Docker daemon is dc.
func New(dc *docker.Client) *Collector { return &Collector{dc: dc} }

// Collect takes a snapshot. Docker errors leave the Docker fields empty.
func (c *Collector) Collect(ctx context.Context) Status {
	s := Status{Arch: runtime.GOARCH, CollectedAt: time.Now().UTC()}
	s.Hostname, _ = os.Hostname()
	s.Kernel = strings.TrimSpace(readFile(c.path("/proc/sys/kernel/osrelease")))
	if cur, ok := readCPU(c.path("/proc/stat")); ok {
		c.mu.Lock()
		s.CPUUsage = cur.usageSince(c.prevCPU)
		c.prevCPU = cur
		c.mu.Unlock()
	}
	if f := strings.Fields(readFile(c.path("/proc/loadavg"))); len(f) > 0 {
		s.Load1, _ = strconv.ParseFloat(f[0], 64)
	}
	total, avail := readMem(c.path("/proc/meminfo"))
	s.MemTotal, s.MemUsed = total, total-avail
	var fs syscall.Statfs_t
	if syscall.Statfs(c.path("/"), &fs) == nil {
		s.DiskTotal = int64(fs.Blocks) * int64(fs.Bsize)
		s.DiskUsed = s.DiskTotal - int64(fs.Bavail)*int64(fs.Bsize)
	}
	s.GPUs = c.gpus()
	s.CPUs = runtime.NumCPU()
	if c.dc != nil {
		if info, err := c.dc.Info(ctx); err == nil {
			s.DockerVersion = info.ServerVersion
			s.OS = info.OperatingSystem
			if info.NCPU > 0 {
				s.CPUs = info.NCPU
			}
			if info.MemTotal > 0 && s.MemTotal == 0 {
				s.MemTotal = info.MemTotal
			}
			if info.Architecture != "" {
				s.Arch = info.Architecture
			}
			for name := range info.Runtimes {
				s.Runtimes = append(s.Runtimes, name)
			}
			sort.Strings(s.Runtimes)
			s.Containers = info.ContainersRunning
		}
		s.Images = c.imageRefs(ctx)
	}
	return s
}

// imageRefs lists images, refreshed at most every 30 s.
func (c *Collector) imageRefs(ctx context.Context) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.imgAt) < 30*time.Second && c.images != nil {
		return c.images
	}
	imgs, err := c.dc.ImageList(ctx)
	if err != nil {
		return c.images
	}
	var out []string
	for _, im := range imgs {
		out = append(out, im.ID)
		out = append(out, im.RepoDigests...)
	}
	sort.Strings(out)
	c.images, c.imgAt = out, time.Now()
	return out
}

// InvalidateImages makes the next snapshot list images again (after a pull).
func (c *Collector) InvalidateImages() {
	c.mu.Lock()
	c.imgAt = time.Time{}
	c.mu.Unlock()
}

func (c *Collector) path(p string) string {
	if c.root == "" {
		return p
	}
	return filepath.Join(c.root, p)
}

func readFile(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

type cpuTimes struct{ busy, total uint64 }

func (cur cpuTimes) usageSince(prev cpuTimes) float64 {
	if prev.total == 0 || cur.total <= prev.total {
		return 0
	}
	u := float64(cur.busy-prev.busy) / float64(cur.total-prev.total)
	if u < 0 {
		return 0
	}
	if u > 1 {
		return 1
	}
	return u
}

// readCPU sums the aggregate "cpu" line of /proc/stat; idle and iowait are
// idle time.
func readCPU(p string) (cpuTimes, bool) {
	f, err := os.Open(p)
	if err != nil {
		return cpuTimes{}, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		var t cpuTimes
		for i, v := range fields[1:] {
			n, _ := strconv.ParseUint(v, 10, 64)
			if i >= 8 { // guest and guest_nice are already in user and nice
				break
			}
			t.total += n
			if i != 3 && i != 4 { // idle, iowait
				t.busy += n
			}
		}
		return t, true
	}
	return cpuTimes{}, false
}

// readMem returns MemTotal and MemAvailable in bytes.
func readMem(p string) (total, avail int64) {
	f, err := os.Open(p)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		n, _ := strconv.ParseInt(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			total = n << 10
		case "MemAvailable:":
			avail = n << 10
		}
	}
	return total, avail
}

var vendors = map[string]string{"0x8086": "intel", "0x1002": "amd", "0x10de": "nvidia"}

// gpus lists DRI render nodes and NVIDIA display controllers from sysfs.
func (c *Collector) gpus() []GPU {
	var out []GPU
	nodes, _ := filepath.Glob(c.path("/sys/class/drm/renderD*"))
	sort.Strings(nodes)
	for _, n := range nodes {
		name := filepath.Base(n)
		vendor := vendors[strings.TrimSpace(readFile(filepath.Join(n, "device/vendor")))]
		if vendor == "" {
			vendor = "other"
		}
		pci := ""
		if target, err := os.Readlink(filepath.Join(n, "device")); err == nil {
			pci = filepath.Base(target)
		}
		out = append(out, GPU{Kind: "dri", Device: "/dev/dri/" + name, Vendor: vendor, PCI: pci})
	}
	devs, _ := filepath.Glob(c.path("/sys/bus/pci/devices/*"))
	sort.Strings(devs)
	idx := 0
	for _, d := range devs {
		if strings.TrimSpace(readFile(filepath.Join(d, "vendor"))) != "0x10de" {
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(readFile(filepath.Join(d, "class"))), "0x03") {
			continue // audio functions and bridges of the card
		}
		out = append(out, GPU{Kind: "nvidia", Device: strconv.Itoa(idx), Vendor: "nvidia", PCI: filepath.Base(d)})
		idx++
	}
	return out
}
