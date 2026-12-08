package sessions

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"webtopui/internal/docker"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// TemplateVars fill {username}, {user_id}, {email}, {workspace_id},
// {session_id} and {attr:NAME} in mapping sources, targets and file contents.
type TemplateVars struct {
	Username, UserID, Email, WorkspaceID, SessionID string
	Attributes                                      map[string]string
}

var (
	templateRe = regexp.MustCompile(`\{([a-z_]+)(?::([A-Za-z0-9_.-]+))?\}`)
	// safeValueRe is what a template value may contain when it lands in a
	// path or volume name: no separators, no traversal.
	safeValueRe  = regexp.MustCompile(`^[A-Za-z0-9._@+-]+$`)
	volumeNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	fileModeRe   = regexp.MustCompile(`^0?[0-7]{3}$`)
)

// Expand replaces template variables. With pathSafe, every substituted value
// must be a single safe path element.
func (v TemplateVars) Expand(tmpl string, pathSafe bool) (string, error) {
	var err error
	out := templateRe.ReplaceAllStringFunc(tmpl, func(m string) string {
		sub := templateRe.FindStringSubmatch(m)
		var val string
		var ok bool
		switch sub[1] {
		case "username":
			val, ok = v.Username, true
		case "user_id":
			val, ok = v.UserID, true
		case "email":
			val, ok = v.Email, true
		case "workspace_id":
			val, ok = v.WorkspaceID, true
		case "session_id":
			val, ok = v.SessionID, true
		case "attr":
			val, ok = v.Attributes[sub[2]]
			if !ok && err == nil {
				err = fmt.Errorf("user attribute %q is not set", sub[2])
			}
		}
		if !ok {
			if err == nil && sub[1] != "attr" {
				err = fmt.Errorf("unknown template variable %s", m)
			}
			return m
		}
		if pathSafe && (!safeValueRe.MatchString(val) || val == "." || val == "..") {
			if err == nil {
				err = fmt.Errorf("value of %s (%q) cannot be used in a path", m, val)
			}
			return m
		}
		return val
	})
	return out, err
}

// CheckTemplate reports unknown variables in tmpl (admin-time validation).
func CheckTemplate(tmpl string) error {
	for _, m := range templateRe.FindAllStringSubmatch(tmpl, -1) {
		switch m[1] {
		case "username", "user_id", "email", "workspace_id", "session_id":
		case "attr":
			if m[2] == "" {
				return errors.New("{attr:NAME} needs a name")
			}
		default:
			return fmt.Errorf("unknown template variable {%s}", m[1])
		}
	}
	return nil
}

// Directories a volume mapping may not cover (the image and kernel interfaces).
var deniedMountTargets = []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/libx32", "/proc",
	"/run", "/sbin", "/sys", "/usr", "/var/run", "/var/lib/docker", "/opt/selkies"}

// Directories a file mapping may not write to.
var deniedFileTargets = []string{"/dev", "/proc", "/sys"}

func under(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// deniedUnder returns the entry of list that p is under ("" when none).
func deniedUnder(p string, list []string) string {
	for _, d := range list {
		if under(p, d) {
			return d
		}
	}
	return ""
}

// cleanAbs checks that p is a clean absolute path.
func cleanAbs(p string) (string, error) {
	if !strings.HasPrefix(p, "/") {
		return "", errors.New("must be an absolute path")
	}
	c := path.Clean(p)
	if c == "/" {
		return "", errors.New("cannot be /")
	}
	return c, nil
}

// MappingRules are the deployment limits for mappings.
type MappingRules struct {
	// BindRoots are host directories bind mappings may use (empty = no bind mappings).
	BindRoots []string
	// ReservedVolumePrefix guards webtopUI's own volumes (profiles).
	ReservedVolumePrefix string
}

// CheckVolume validates a volume mapping as stored (templates unexpanded).
func (r MappingRules) CheckVolume(v *store.VolumeMapping) error {
	if err := CheckTemplate(v.Source); err != nil {
		return err
	}
	if err := CheckTemplate(v.Target); err != nil {
		return err
	}
	if _, err := cleanAbs(v.Target); err != nil {
		return fmt.Errorf("target %w", err)
	}
	for _, d := range deniedMountTargets {
		if under(path.Clean(v.Target), d) {
			return fmt.Errorf("target cannot be under %s", d)
		}
	}
	switch v.SourceType {
	case "volume":
		if v.Source == "" {
			return errors.New("source volume name is required")
		}
	case "bind":
		if len(r.BindRoots) == 0 {
			return errors.New("bind mappings are disabled; set docker.bind_mount_roots (WEBTOPUI_BIND_MOUNT_ROOTS)")
		}
		if _, err := cleanAbs(v.Source); err != nil {
			return fmt.Errorf("source %w", err)
		}
		if !r.inRoots(path.Clean(v.Source)) {
			return fmt.Errorf("source must be under one of %s", strings.Join(r.BindRoots, ", "))
		}
	default:
		return errors.New("source_type must be volume or bind")
	}
	return nil
}

func (r MappingRules) inRoots(p string) bool {
	for _, root := range r.BindRoots {
		if under(p, path.Clean(root)) && p != path.Clean(root) {
			return true
		}
	}
	return false
}

// CheckFile validates a file mapping as stored.
func (r MappingRules) CheckFile(f *store.FileMapping) error {
	if err := CheckTemplate(f.Target); err != nil {
		return err
	}
	if err := CheckTemplate(f.Content); err != nil {
		return err
	}
	t, err := cleanAbs(f.Target)
	if err != nil {
		return fmt.Errorf("target %w", err)
	}
	for _, d := range deniedFileTargets {
		if under(t, d) {
			return fmt.Errorf("target cannot be under %s", d)
		}
	}
	if len(f.Content) > 1<<20 {
		return errors.New("content is limited to 1 MiB")
	}
	if f.Mode != "" && !fileModeRe.MatchString(f.Mode) {
		return errors.New("mode must be octal like 0644")
	}
	if f.Owner != "" && f.Owner != "root" && f.Owner != "user" {
		return errors.New("owner must be root or user")
	}
	return nil
}

// Render expands mappings for one launch into mounts and files. Later
// mappings (more specific scopes) replace earlier ones with the same target.
func (r MappingRules) Render(ms []*store.Mapping, v TemplateVars) ([]docker.Mount, []runtime.File, error) {
	mounts := map[string]docker.Mount{}
	files := map[string]runtime.File{}
	var mountOrder, fileOrder []string
	for _, m := range ms {
		switch {
		case m.Kind == "volume" && m.Volume != nil:
			if err := r.CheckVolume(m.Volume); err != nil {
				return nil, nil, fmt.Errorf("mapping %q: %w", m.Name, err)
			}
			src, err := v.Expand(m.Volume.Source, true)
			if err != nil {
				return nil, nil, fmt.Errorf("mapping %q: %w", m.Name, err)
			}
			dst, err := v.Expand(m.Volume.Target, true)
			if err != nil {
				return nil, nil, fmt.Errorf("mapping %q: %w", m.Name, err)
			}
			dst = path.Clean(dst)
			if d := deniedUnder(dst, deniedMountTargets); d != "" || dst == "/" {
				return nil, nil, fmt.Errorf("mapping %q: target %s is not allowed", m.Name, dst)
			}
			mt := docker.Mount{Type: m.Volume.SourceType, Source: src, Target: dst, ReadOnly: m.Volume.ReadOnly}
			if m.Volume.SourceType == "bind" {
				src = path.Clean(src)
				if !r.inRoots(src) {
					return nil, nil, fmt.Errorf("mapping %q: source leaves the allowed directories", m.Name)
				}
				mt.Source = src
				mt.BindOptions = &docker.BindOptions{CreateMountpoint: true}
			} else if !volumeNameRe.MatchString(src) || (r.ReservedVolumePrefix != "" && strings.HasPrefix(src, r.ReservedVolumePrefix)) {
				return nil, nil, fmt.Errorf("mapping %q: %q is not a usable volume name", m.Name, src)
			}
			if _, ok := mounts[dst]; !ok {
				mountOrder = append(mountOrder, dst)
			}
			mounts[dst] = mt
		case m.Kind == "file" && m.File != nil:
			if err := r.CheckFile(m.File); err != nil {
				return nil, nil, fmt.Errorf("mapping %q: %w", m.Name, err)
			}
			dst, err := v.Expand(m.File.Target, true)
			if err != nil {
				return nil, nil, fmt.Errorf("mapping %q: %w", m.Name, err)
			}
			body, err := v.Expand(m.File.Content, false)
			if err != nil {
				return nil, nil, fmt.Errorf("mapping %q: %w", m.Name, err)
			}
			mode := int64(0o644)
			if m.File.Mode != "" {
				mode, _ = strconv.ParseInt(m.File.Mode, 8, 32)
			}
			if d := deniedUnder(path.Clean(dst), deniedFileTargets); d != "" {
				return nil, nil, fmt.Errorf("mapping %q: target cannot be under %s", m.Name, d)
			}
			f := runtime.File{Path: path.Clean(dst), Content: []byte(body), Mode: mode}
			if m.File.Owner == "user" {
				f.UID, f.GID = runtime.DesktopUID, runtime.DesktopUID
			}
			if _, ok := files[f.Path]; !ok {
				fileOrder = append(fileOrder, f.Path)
			}
			files[f.Path] = f
		}
	}
	var outM []docker.Mount
	for _, k := range mountOrder {
		outM = append(outM, mounts[k])
	}
	var outF []runtime.File
	for _, k := range fileOrder {
		outF = append(outF, files[k])
	}
	return outM, outF, nil
}
