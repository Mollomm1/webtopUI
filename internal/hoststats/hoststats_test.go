package hoststats

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, root, p, s string) {
	t.Helper()
	full := filepath.Join(root, p)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCollectFromProcAndSys(t *testing.T) {
	root := t.TempDir()
	write(t, root, "/proc/stat", "cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 1 2 3 4\n")
	write(t, root, "/proc/meminfo", "MemTotal:       8000000 kB\nMemFree:  10 kB\nMemAvailable:   6000000 kB\n")
	write(t, root, "/proc/loadavg", "0.75 0.50 0.25 1/100 123\n")
	write(t, root, "/proc/sys/kernel/osrelease", "6.8.0-test\n")
	// An Intel render node, a virtio one, and an NVIDIA card with its audio function.
	pciIntel := filepath.Join(root, "/sys/devices/pci0000:00/0000:00:02.0")
	write(t, root, "/sys/devices/pci0000:00/0000:00:02.0/vendor", "0x8086\n")
	if err := os.MkdirAll(filepath.Join(root, "/sys/class/drm/renderD128"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pciIntel, filepath.Join(root, "/sys/class/drm/renderD128/device")); err != nil {
		t.Fatal(err)
	}
	write(t, root, "/sys/class/drm/renderD129/device/vendor", "0x1af4\n")
	write(t, root, "/sys/bus/pci/devices/0000:01:00.0/vendor", "0x10de\n")
	write(t, root, "/sys/bus/pci/devices/0000:01:00.0/class", "0x030000\n")
	write(t, root, "/sys/bus/pci/devices/0000:01:00.1/vendor", "0x10de\n")
	write(t, root, "/sys/bus/pci/devices/0000:01:00.1/class", "0x040300\n")

	c := &Collector{root: root}
	s := c.Collect(context.Background())
	if s.MemTotal != 8000000<<10 || s.MemUsed != 2000000<<10 {
		t.Fatalf("memory: %d/%d", s.MemUsed, s.MemTotal)
	}
	if s.Load1 != 0.75 || s.Kernel != "6.8.0-test" {
		t.Fatalf("load %v kernel %q", s.Load1, s.Kernel)
	}
	if s.CPUUsage != 0 {
		t.Fatalf("first sample has no usage, got %v", s.CPUUsage)
	}
	// 200 more busy jiffies out of 400 → 50 %.
	write(t, root, "/proc/stat", "cpu  200 0 200 900 100 0 0 0 0 0\n")
	if s = c.Collect(context.Background()); s.CPUUsage != 0.5 {
		t.Fatalf("cpu usage %v, want 0.5", s.CPUUsage)
	}
	want := []GPU{
		{Kind: "dri", Device: "/dev/dri/renderD128", Vendor: "intel", PCI: "0000:00:02.0"},
		{Kind: "dri", Device: "/dev/dri/renderD129", Vendor: "other"},
		{Kind: "nvidia", Device: "0", Vendor: "nvidia", PCI: "0000:01:00.0"},
	}
	if len(s.GPUs) != len(want) {
		t.Fatalf("gpus %+v", s.GPUs)
	}
	for i := range want {
		if s.GPUs[i] != want[i] {
			t.Fatalf("gpu %d: %+v, want %+v", i, s.GPUs[i], want[i])
		}
	}
	if s.DiskTotal <= 0 || s.DiskUsed < 0 {
		t.Fatalf("disk %d/%d", s.DiskUsed, s.DiskTotal)
	}
}

func TestCollectThisHost(t *testing.T) {
	s := New(nil).Collect(context.Background())
	if s.MemTotal <= 0 || s.CPUs <= 0 {
		t.Fatalf("%+v", s)
	}
}
