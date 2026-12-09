package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"strconv"
	"strings"

	"webtopui/internal/docker"
)

const (
	// DefaultImage is the rclone image of mount sidecars.
	DefaultImage = "rclone/rclone:1.76.0"
	// DefaultConfigPath is where the caller writes the rclone.conf inside
	// the sidecar (before starting it). rclone writes refreshed OAuth
	// tokens back to it, so it must stay writable.
	DefaultConfigPath = "/config/rclone/rclone.conf"
	// SidecarRoot is where the sidecar binds the parent of HostDir.
	SidecarRoot = "/mnt/storage"
	// DefaultUID is the LinuxServer desktop user (abc), owner of the files.
	DefaultUID = 911

	sidecarMemory    = 256 << 20
	sidecarPids      = 256
	sidecarStopAfter = 30 // seconds for rclone to unmount on SIGTERM
	cacheDir         = "/tmp/rclone-cache"
	// rcSocket serves rclone's remote control inside the sidecar only.
	rcSocket = "/tmp/rclone-rc.sock"
)

var (
	containerNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	// hostDirRe keeps HostDir safe in the sidecar's shell script, Docker's
	// bind syntax and /proc/mounts (which escapes white space).
	hostDirRe = regexp.MustCompile(`^(/[A-Za-z0-9_][A-Za-z0-9_.@+-]*)+$`)
)

// MountSpec describes the rclone sidecar of one storage mapping.
//
// The sidecar runs on the session's Docker host. It binds the parent of
// HostDir at SidecarRoot with shared propagation and mounts the remote
// (FUSE) on SidecarRoot/<base of HostDir>, so the mount appears at HostDir
// on the host. The session binds HostDir with slave propagation. Verified
// with rclone 1.76.0 on Docker 29.1 and Linux 7.0:
//
//   - Start the session container before the sidecar. A bind of a plain
//     directory receives the FUSE mount later, and loses and regains it
//     when the sidecar stops and starts again. A session started while the
//     FUSE mount is already live binds that mount itself, and its view dies
//     (ENOTCONN) for good once that sidecar stops.
//   - Read-only must be enforced by rclone (--read-only): a read-only bind
//     in the session does not cover a mount that propagates in later.
//   - A sidecar that is killed (SIGKILL, OOM, docker rm -f) leaves a dead
//     FUSE mount on the host at HostDir. Docker refuses to start a container
//     whose bind source is such a mount, which is why the sidecar binds the
//     parent; its start-up script lazily unmounts a stale mount (the unmount
//     propagates to the host and the session) before mounting again. Stop
//     sidecars with docker stop (rclone unmounts on SIGTERM); Cleanup
//     removes a stale mount when no sidecar will run again.
//   - Writes are cached in the sidecar and uploaded 5 s after the file is
//     closed. rclone does not wait for pending uploads when stopped, but
//     the cache is in the container's writable layer and the same container
//     resumes them when started again. Before stopping a sidecar for good,
//     stop the session and wait until StatsCommand reports nothing pending.
//   - The sidecar needs /dev/fuse, CAP_SYS_ADMIN and no AppArmor profile
//     (Docker's default profile denies mount); every other capability is
//     dropped. The desktop container needs no extra privileges.
type MountSpec struct {
	Name  string // container name
	Image string // "" = DefaultImage
	// Remote is what rclone mounts (RemotePath).
	Remote string
	// HostDir is the host directory the remote appears at, which the
	// session binds. Its parent is bound into the sidecar, so give each
	// session (or mapping) its own parent, for example
	// /run/webtopui/storage/<session>/<mapping>. The parent must be on a
	// shared mount of the Docker host (/, /run or /tmp on a systemd host);
	// Docker creates both directories (root, 0755) when missing.
	HostDir  string
	ReadOnly bool
	// UID and GID own the files in the mount (0 = DefaultUID).
	UID, GID int
	Labels   map[string]string
	// ConfigPath is the rclone.conf inside the sidecar ("" = DefaultConfigPath).
	ConfigPath string
	// Network is the sidecar's network mode ("" = Docker's default bridge).
	// rclone reaches the remote from there, outside the session's egress
	// rules.
	Network string
}

// SessionBind is a bind mount with mount propagation.
type SessionBind struct {
	Source      string `json:"source"`
	Target      string `json:"target"`
	ReadOnly    bool   `json:"read_only"`
	Propagation string `json:"propagation"` // rshared | rslave
}

// Mount is b as a bind mount; Docker creates a missing source directory.
func (b SessionBind) Mount() docker.Mount {
	return docker.Mount{Type: "bind", Source: b.Source, Target: b.Target, ReadOnly: b.ReadOnly,
		BindOptions: &docker.BindOptions{CreateMountpoint: true, Propagation: b.Propagation}}
}

// Bind is b in the HostConfig.Binds syntax (host:container[:ro][,propagation]).
func (b SessionBind) Bind() string {
	var opts []string
	if b.ReadOnly {
		opts = append(opts, "ro")
	}
	if b.Propagation != "" {
		opts = append(opts, b.Propagation)
	}
	out := b.Source + ":" + b.Target
	if len(opts) > 0 {
		out += ":" + strings.Join(opts, ",")
	}
	return out
}

func (s MountSpec) image() string {
	if s.Image == "" {
		return DefaultImage
	}
	return s.Image
}

func (s MountSpec) configPath() string {
	if s.ConfigPath == "" {
		return DefaultConfigPath
	}
	return s.ConfigPath
}

func (s MountSpec) ids() (int, int) {
	if s.UID == 0 && s.GID == 0 {
		return DefaultUID, DefaultUID
	}
	return s.UID, s.GID
}

// MountPoint is where rclone mounts the remote inside the sidecar.
func (s MountSpec) MountPoint() string { return SidecarRoot + "/" + path.Base(s.HostDir) }

func (s MountSpec) check() error {
	if s.Name != "" && !containerNameRe.MatchString(s.Name) {
		return fmt.Errorf("invalid container name %q", s.Name)
	}
	if !strings.HasPrefix(s.Remote, RemoteName+":") {
		return fmt.Errorf("remote must start with %q", RemoteName+":")
	}
	if !hostDirRe.MatchString(s.HostDir) || path.Clean(s.HostDir) != s.HostDir || path.Dir(s.HostDir) == "/" {
		return fmt.Errorf("host directory %q must be a clean absolute path, at least two levels deep, of letters, digits and ._@+-", s.HostDir)
	}
	if c := s.configPath(); !path.IsAbs(c) || path.Clean(c) != c || strings.HasPrefix(c, SidecarRoot+"/") || c == SidecarRoot {
		return errors.New("config path must be a clean absolute path outside " + SidecarRoot)
	}
	if s.UID < 0 || s.GID < 0 {
		return errors.New("uid and gid must not be negative")
	}
	return nil
}

// Command is the rclone command line of the sidecar.
func (s MountSpec) Command() []string {
	uid, gid := s.ids()
	args := []string{"mount", s.Remote, s.MountPoint(),
		"--config", s.configPath(),
		"--allow-other",
		"--uid", strconv.Itoa(uid), "--gid", strconv.Itoa(gid),
		"--umask", "002",
		"--dir-cache-time", "30s",
		"--vfs-cache-mode", "writes",
		"--cache-dir", cacheDir,
		"--log-level", "NOTICE",
		"--rc", "--rc-addr", "unix://" + rcSocket, "--rc-no-auth",
	}
	if s.ReadOnly {
		args = append(args, "--read-only")
	}
	return args
}

// Container returns the sidecar's container and host configuration.
// HostConfig.Mounts[0] binds HostDir's parent with rshared propagation;
// without it the FUSE mount would stay inside the sidecar.
//
// The entrypoint is a short /bin/sh script: it unmounts a stale mount and
// removes the remote-control socket left by a killed predecessor, creates
// the mount point and execs rclone with Cmd (Command). The caller writes
// the rclone.conf to ConfigPath (mode 0600) before starting the sidecar,
// then waits for ReadyCommand.
func (s MountSpec) Container() (docker.ContainerConfig, docker.HostConfig, error) {
	if err := s.check(); err != nil {
		return docker.ContainerConfig{}, docker.HostConfig{}, err
	}
	mp := s.MountPoint()
	script := "umount -l " + mp + " 2>/dev/null; rm -f " + rcSocket + "; mkdir -p " + mp + ` && exec rclone "$@"`
	cfg, hc := s.base([]string{"/bin/sh", "-c", script, "rclone-mount"})
	cfg.Cmd = s.Command()
	hc.NetworkMode = s.Network
	return cfg, hc, nil
}

// Cleanup returns a one-shot container that removes a stale mount at
// HostDir, and the directory, after a sidecar was killed. It exits 0 when
// there is nothing to do.
func (s MountSpec) Cleanup() (docker.ContainerConfig, docker.HostConfig, error) {
	if err := s.check(); err != nil {
		return docker.ContainerConfig{}, docker.HostConfig{}, err
	}
	mp := s.MountPoint()
	cfg, hc := s.base([]string{"/bin/sh", "-c", "umount -l " + mp + " 2>/dev/null; rmdir " + mp + " 2>/dev/null; exit 0"})
	hc.NetworkMode = "none"
	return cfg, hc, nil
}

func (s MountSpec) base(entrypoint []string) (docker.ContainerConfig, docker.HostConfig) {
	stop := sidecarStopAfter
	cfg := docker.ContainerConfig{
		Image:       s.image(),
		Entrypoint:  entrypoint,
		Labels:      maps.Clone(s.Labels),
		StopTimeout: &stop,
	}
	pids := int64(sidecarPids)
	hc := docker.HostConfig{
		Memory:        sidecarMemory,
		MemorySwap:    sidecarMemory,
		PidsLimit:     &pids,
		Mounts:        []docker.Mount{s.SidecarBind().Mount()},
		Devices:       []docker.DeviceMapping{{PathOnHost: "/dev/fuse", PathInContainer: "/dev/fuse", CgroupPermissions: "rwm"}},
		CapDrop:       []string{"ALL"},
		CapAdd:        []string{"SYS_ADMIN"},
		SecurityOpt:   []string{"apparmor=unconfined", "no-new-privileges=true"},
		RestartPolicy: map[string]string{"Name": "no"},
		LogConfig:     &docker.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "5m", "max-file": "2"}},
	}
	return cfg, hc
}

// SidecarBind is the sidecar's bind of HostDir's parent, with the shared
// propagation that carries the FUSE mount back to the host.
func (s MountSpec) SidecarBind() SessionBind {
	return SessionBind{Source: path.Dir(s.HostDir), Target: SidecarRoot, Propagation: "rshared"}
}

// SessionMount is the session container's bind of the mount at target,
// with slave propagation (add its Mount to the session's HostConfig). Start
// the session before the sidecar (see MountSpec). ReadOnly mirrors the
// mapping, but rclone's --read-only is what enforces it.
func (s MountSpec) SessionMount(target string) SessionBind {
	return SessionBind{Source: s.HostDir, Target: path.Clean(target), ReadOnly: s.ReadOnly, Propagation: "rslave"}
}

// ReadyCommand exits 0 inside the sidecar once the remote is mounted.
func (s MountSpec) ReadyCommand() []string {
	return []string{"grep", "-q", " " + s.MountPoint() + " fuse.rclone ", "/proc/mounts"}
}

// StatsCommand prints the mount's VFS statistics as JSON (rclone's
// vfs/stats) when run inside the sidecar; ParseStats reads them.
func (s MountSpec) StatsCommand() []string {
	return []string{"rclone", "rc", "--unix-socket", rcSocket, "vfs/stats"}
}

// Stats is the upload state of a mount.
type Stats struct {
	UploadsInProgress int  `json:"uploadsInProgress"`
	UploadsQueued     int  `json:"uploadsQueued"`
	ErroredFiles      int  `json:"erroredFiles"`
	OutOfSpace        bool `json:"outOfSpace"`
}

// Pending is the number of files not uploaded yet.
func (st Stats) Pending() int { return st.UploadsInProgress + st.UploadsQueued }

// ParseStats reads the output of StatsCommand.
func ParseStats(out []byte) (Stats, error) {
	var v struct {
		DiskCache *Stats `json:"diskCache"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return Stats{}, fmt.Errorf("rclone vfs/stats: %w", err)
	}
	if v.DiskCache == nil {
		return Stats{}, errors.New("rclone vfs/stats: no disk cache in the output")
	}
	return *v.DiskCache, nil
}
