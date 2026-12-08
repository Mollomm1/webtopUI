package api

import (
	"context"
	"strings"

	"webtopui/internal/catalog"
	"webtopui/internal/docker"
	"webtopui/internal/policy"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// Compatibility-warning keys of the workspace graphics fields.
const (
	warnKeyGPU     = "gpu"
	warnKeyWayland = "force_wayland"
)

// graphicsWarnings lists the reasons a workspace's GPU or Wayland setting may
// not work on this host or image.
func (a *API) graphicsWarnings(ctx context.Context, w *store.Workspace) []policy.Warning {
	var entry *catalog.Entry
	if a.reg != nil {
		entry, _ = a.reg.ForImage(w.RegistryID, w.Image)
	}
	var nvidiaRuntime *bool
	if w.GPU == runtime.GPUNvidia && a.mgr != nil {
		if ok, err := a.mgr.Runtime().HasRuntime(ctx, runtime.NvidiaRuntime); err == nil {
			nvidiaRuntime = &ok
		}
	}
	return graphicsWarnings(w, entry, nvidiaRuntime)
}

// graphicsWarnings is graphicsWarnings without I/O. entry is the workspace's
// registry entry (nil for custom images); nvidiaRuntime is nil when unknown.
func graphicsWarnings(w *store.Workspace, entry *catalog.Entry, nvidiaRuntime *bool) []policy.Warning {
	var out []policy.Warning
	if w.GPU == runtime.GPUNvidia {
		if _, tag := docker.SplitRef(w.Image); strings.Contains(strings.ToLower(tag), "alpine") {
			out = append(out, policy.Warning{Key: warnKeyGPU, Message: "LinuxServer's Alpine-based images do not support NVIDIA GPUs. Use an Ubuntu, Debian, Fedora or Arch flavor, or an Intel/AMD GPU."})
		}
		if nvidiaRuntime != nil && !*nvidiaRuntime {
			out = append(out, policy.Warning{Key: warnKeyGPU, Message: "Docker on this host has no nvidia runtime, so sessions will likely fail to start. Install the NVIDIA driver (580 or newer) and the NVIDIA Container Toolkit, run nvidia-ctk runtime configure --runtime=docker and restart Docker."})
		}
	}
	if w.ForceWayland && entry != nil && entry.Wayland == catalog.WaylandNo {
		out = append(out, policy.Warning{Key: warnKeyWayland, Message: "LinuxServer does not list Wayland support for this flavor, so its desktop may not start. Turn off Force Wayland, or use a flavor that supports it, such as Ubuntu XFCE, Ubuntu KDE or any i3 flavor."})
	}
	return out
}
