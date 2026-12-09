package storage

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func testSpec() MountSpec {
	return MountSpec{
		Name: "webtopui-storage-s1-m1", Remote: "remote:data/users/alice",
		HostDir: "/run/webtopui/storage/s1/m1", Labels: map[string]string{"webtopui.managed": "true"},
		Network: "webtopui-storage",
	}
}

func TestSidecarContainer(t *testing.T) {
	s := testSpec()
	cfg, hc, err := s.Container()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Image != DefaultImage || cfg.StopTimeout == nil || *cfg.StopTimeout != 30 || cfg.Labels["webtopui.managed"] != "true" || len(cfg.Env) != 0 {
		t.Errorf("config %+v", cfg)
	}
	if !reflect.DeepEqual(cfg.Entrypoint, []string{"/bin/sh", "-c",
		`umount -l /mnt/storage/m1 2>/dev/null; rm -f /tmp/rclone-rc.sock; mkdir -p /mnt/storage/m1 && exec rclone "$@"`, "rclone-mount"}) {
		t.Errorf("entrypoint %q", cfg.Entrypoint)
	}
	want := []string{"mount", "remote:data/users/alice", "/mnt/storage/m1", "--config", "/config/rclone/rclone.conf",
		"--allow-other", "--uid", "911", "--gid", "911", "--umask", "002", "--dir-cache-time", "30s",
		"--vfs-cache-mode", "writes", "--cache-dir", "/tmp/rclone-cache", "--log-level", "NOTICE",
		"--rc", "--rc-addr", "unix:///tmp/rclone-rc.sock", "--rc-no-auth"}
	if !reflect.DeepEqual(cfg.Cmd, want) {
		t.Errorf("cmd\n%q\nwant\n%q", cfg.Cmd, want)
	}
	if len(hc.Mounts) != 1 {
		t.Fatalf("mounts %+v", hc.Mounts)
	}
	m := hc.Mounts[0]
	if m.Type != "bind" || m.Source != "/run/webtopui/storage/s1" || m.Target != "/mnt/storage" || m.ReadOnly ||
		m.BindOptions == nil || !m.BindOptions.CreateMountpoint || m.BindOptions.Propagation != "rshared" {
		t.Errorf("mount %+v", m)
	}
	if b := s.SidecarBind(); b.Source != m.Source || b.Target != m.Target || b.Propagation != "rshared" ||
		b.Bind() != "/run/webtopui/storage/s1:/mnt/storage:rshared" {
		t.Errorf("sidecar bind %+v", b)
	}
	if len(hc.Devices) != 1 || hc.Devices[0].PathOnHost != "/dev/fuse" || hc.Devices[0].PathInContainer != "/dev/fuse" || hc.Devices[0].CgroupPermissions != "rwm" {
		t.Errorf("devices %+v", hc.Devices)
	}
	if !reflect.DeepEqual(hc.CapDrop, []string{"ALL"}) || !reflect.DeepEqual(hc.CapAdd, []string{"SYS_ADMIN"}) || hc.Privileged {
		t.Errorf("caps %v %v", hc.CapDrop, hc.CapAdd)
	}
	if !slices.Contains(hc.SecurityOpt, "apparmor=unconfined") || !slices.Contains(hc.SecurityOpt, "no-new-privileges=true") {
		t.Errorf("security %v", hc.SecurityOpt)
	}
	if hc.Memory != 256<<20 || hc.MemorySwap != hc.Memory || hc.PidsLimit == nil || *hc.PidsLimit != 256 ||
		hc.RestartPolicy["Name"] != "no" || hc.NetworkMode != "webtopui-storage" || hc.PublishAll || hc.PortBindings != nil {
		t.Errorf("host config %+v", hc)
	}

	// Labels are copied, not shared.
	cfg.Labels["x"] = "y"
	if _, ok := s.Labels["x"]; ok {
		t.Error("labels shared with the spec")
	}
}

func TestSidecarOptions(t *testing.T) {
	s := testSpec()
	s.ReadOnly, s.UID, s.GID, s.Image, s.ConfigPath, s.Network = true, 1000, 100, "rclone/rclone:1.70.0", "/etc/rc.conf", ""
	cfg, hc, err := s.Container()
	if err != nil {
		t.Fatal(err)
	}
	cmd := strings.Join(cfg.Cmd, " ")
	if cfg.Image != "rclone/rclone:1.70.0" || cfg.Cmd[len(cfg.Cmd)-1] != "--read-only" ||
		!strings.Contains(cmd, "--uid 1000 --gid 100") || !strings.Contains(cmd, "--config /etc/rc.conf") || hc.NetworkMode != "" {
		t.Errorf("cmd %s, image %s, network %q", cmd, cfg.Image, hc.NetworkMode)
	}
	b := s.SessionMount("/config/Cloud/Drive/")
	if b != (SessionBind{Source: "/run/webtopui/storage/s1/m1", Target: "/config/Cloud/Drive", ReadOnly: true, Propagation: "rslave"}) {
		t.Errorf("session bind %+v", b)
	}
	if b.Bind() != "/run/webtopui/storage/s1/m1:/config/Cloud/Drive:ro,rslave" {
		t.Errorf("bind %s", b.Bind())
	}
	if m := b.Mount(); m.Type != "bind" || m.Source != b.Source || m.Target != b.Target || !m.ReadOnly ||
		m.BindOptions == nil || !m.BindOptions.CreateMountpoint || m.BindOptions.Propagation != "rslave" {
		t.Errorf("session mount %+v", m)
	}
	if got := (SessionBind{Source: "/a", Target: "/b"}).Bind(); got != "/a:/b" {
		t.Errorf("bind %s", got)
	}
	if !reflect.DeepEqual(s.ReadyCommand(), []string{"grep", "-q", " /mnt/storage/m1 fuse.rclone ", "/proc/mounts"}) {
		t.Errorf("ready %q", s.ReadyCommand())
	}
	if !reflect.DeepEqual(s.StatsCommand(), []string{"rclone", "rc", "--unix-socket", "/tmp/rclone-rc.sock", "vfs/stats"}) {
		t.Errorf("stats %q", s.StatsCommand())
	}
}

func TestSidecarCleanup(t *testing.T) {
	s := testSpec()
	cfg, hc, err := s.Cleanup()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.Entrypoint, []string{"/bin/sh", "-c", "umount -l /mnt/storage/m1 2>/dev/null; rmdir /mnt/storage/m1 2>/dev/null; exit 0"}) || cfg.Cmd != nil {
		t.Errorf("cleanup %q %q", cfg.Entrypoint, cfg.Cmd)
	}
	if hc.NetworkMode != "none" || hc.Mounts[0].Source != "/run/webtopui/storage/s1" || hc.Mounts[0].BindOptions.Propagation != "rshared" ||
		!slices.Equal(hc.CapAdd, []string{"SYS_ADMIN"}) {
		t.Errorf("cleanup host config %+v", hc)
	}
}

func TestSidecarInvalid(t *testing.T) {
	for name, mod := range map[string]func(*MountSpec){
		"name":             func(s *MountSpec) { s.Name = "-bad name" },
		"remote":           func(s *MountSpec) { s.Remote = "other:x" },
		"remote flag":      func(s *MountSpec) { s.Remote = "--config=/x" },
		"relative dir":     func(s *MountSpec) { s.HostDir = "run/x/y" },
		"shallow dir":      func(s *MountSpec) { s.HostDir = "/m1" },
		"unclean dir":      func(s *MountSpec) { s.HostDir = "/run/x/../y" },
		"dot dir":          func(s *MountSpec) { s.HostDir = "/run/x/." },
		"trailing slash":   func(s *MountSpec) { s.HostDir = "/run/x/y/" },
		"space in dir":     func(s *MountSpec) { s.HostDir = "/run/x/a b" },
		"shell in dir":     func(s *MountSpec) { s.HostDir = "/run/x/$(reboot)" },
		"colon in dir":     func(s *MountSpec) { s.HostDir = "/run/x/a:b" },
		"config in root":   func(s *MountSpec) { s.ConfigPath = "/mnt/storage/rclone.conf" },
		"relative config":  func(s *MountSpec) { s.ConfigPath = "rclone.conf" },
		"negative uid":     func(s *MountSpec) { s.UID = -1 },
		"root dir":         func(s *MountSpec) { s.HostDir = "/" },
		"empty host dir":   func(s *MountSpec) { s.HostDir = "" },
		"dotdot component": func(s *MountSpec) { s.HostDir = "/run/../m" },
	} {
		s := testSpec()
		mod(&s)
		if _, _, err := s.Container(); err == nil {
			t.Errorf("%s: accepted %+v", name, s)
		}
		if _, _, err := s.Cleanup(); err == nil {
			t.Errorf("%s: cleanup accepted", name)
		}
	}
	s := testSpec()
	s.Name = ""
	if _, _, err := s.Container(); err != nil {
		t.Errorf("empty name: %v", err)
	}
}

func TestParseStats(t *testing.T) {
	// Trimmed output of `rclone rc vfs/stats` (rclone v1.76.0).
	out := `{
	"diskCache": {"bytesUsed": 0, "erroredFiles": 1, "files": 2, "hashType": 1, "outOfSpace": false,
		"path": "/tmp/rclone-cache/vfs/remote/p4bucket/users/alice", "uploadsInProgress": 1, "uploadsQueued": 2},
	"fs": "remote:p4bucket/users/alice", "inUse": 1, "metadataCache": {"dirs": 1, "files": 5}, "opt": {"CacheMode": 2}
}`
	st, err := ParseStats([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if st != (Stats{UploadsInProgress: 1, UploadsQueued: 2, ErroredFiles: 1}) || st.Pending() != 3 {
		t.Errorf("stats %+v", st)
	}
	if _, err := ParseStats([]byte(`{"fs":"remote:"}`)); err == nil {
		t.Error("no disk cache accepted")
	}
	if _, err := ParseStats([]byte(`Failed to rc: connection refused`)); err == nil {
		t.Error("error output accepted")
	}
}
