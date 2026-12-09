package runtime

import (
	"context"
	"sort"
)

// Sandboxing runtimes a workspace may choose.
const (
	GVisorRuntime = "runsc"
	SysboxRuntime = "sysbox-runc"
)

// RuntimeInfo describes an OCI runtime for the workspace editor.
type RuntimeInfo struct {
	Name           string
	Label          string
	Description    string
	Available      bool
	DockerInDocker bool
}

var knownRuntimes = []RuntimeInfo{
	{Name: "", Label: "Docker default", Description: "The Docker daemon's default runtime (usually runc).", Available: true},
	{Name: GVisorRuntime, Label: "gVisor (runsc)",
		Description: "Runs the session on gVisor's user-space kernel: a much smaller kernel attack surface, some CPU and I/O overhead. No GPU acceleration."},
	{Name: SysboxRuntime, Label: "Sysbox",
		Description:    "System containers: root inside the session is not root on the host, and Docker can run inside the session without privileged mode.",
		DockerInDocker: true},
}

// builtinRuntimes are Docker's own names for the default runtime.
var builtinRuntimes = map[string]bool{"runc": true, "io.containerd.runc.v2": true, NvidiaRuntime: true, "crun": false}

// Runtimes lists the runtimes a workspace may use and whether Docker has
// them; other runtimes registered in Docker are listed too.
func (d *Driver) Runtimes(ctx context.Context) ([]RuntimeInfo, error) {
	info, err := d.dc.Info(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RuntimeInfo, 0, len(knownRuntimes)+2)
	seen := map[string]bool{}
	for _, r := range knownRuntimes {
		if r.Name != "" {
			_, r.Available = info.Runtimes[r.Name]
		}
		seen[r.Name] = true
		out = append(out, r)
	}
	var others []string
	for name := range info.Runtimes {
		if !seen[name] && !builtinRuntimes[name] {
			others = append(others, name)
		}
	}
	sort.Strings(others)
	for _, name := range others {
		out = append(out, RuntimeInfo{Name: name, Label: name, Description: "A runtime registered in this Docker daemon.",
			Available: true})
	}
	return out, nil
}

// RuntimeSupportsDinD reports whether Docker can run inside sessions of a runtime.
func RuntimeSupportsDinD(name string) bool { return name == SysboxRuntime }
