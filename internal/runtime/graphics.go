package runtime

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"webtopui/internal/docker"
)

// GPU kinds of a workspace (ADR 0012).
const (
	GPUNone   = "none"   // software rendering and encoding
	GPUDRI    = "dri"    // Intel or AMD (Mesa) through one DRI render node
	GPUNvidia = "nvidia" // NVIDIA through the NVIDIA Container Toolkit
)

// DefaultRenderNode is the render node of a DRI workspace that names none:
// the host's first GPU.
const DefaultRenderNode = "/dev/dri/renderD128"

// NvidiaModeset is given to NVIDIA sessions when the host has it. LinuxServer
// documents it as required for Vulkan; hosts without it still get the GPU.
const NvidiaModeset = "/dev/nvidia-modeset"

// NvidiaRuntime is the OCI runtime the NVIDIA Container Toolkit registers.
const NvidiaRuntime = "nvidia"

// Graphics is how a session renders and encodes.
type Graphics struct {
	// GPU is GPUNone, GPUDRI or GPUNvidia.
	GPU string
	// Device picks the GPU: a DRI render node ("" = DefaultRenderNode), or
	// NVIDIA GPU indexes or UUIDs separated by commas ("" = all GPUs).
	Device string
	// ForceWayland runs the session on Selkies' Wayland compositor, with
	// Xwayland for X11 apps, instead of the image's default display stack.
	ForceWayland bool
}

// ValidGPU reports whether kind is a GPU kind.
func ValidGPU(kind string) bool {
	return kind == GPUNone || kind == GPUDRI || kind == GPUNvidia
}

var (
	renderNodeRe = regexp.MustCompile(`^/dev/dri/renderD[0-9]{3}$`)
	nvidiaIDRe   = regexp.MustCompile(`^(?:[0-9]{1,3}|(?:GPU|MIG)-[A-Za-z0-9/-]{1,100})$`)
)

// NormalizeGPUDevice checks device for a GPU kind and returns its canonical
// form, where "" is the kind's default. Devices of GPUNone are dropped.
func NormalizeGPUDevice(kind, device string) (string, error) {
	device = strings.TrimSpace(device)
	switch kind {
	case GPUNone:
		return "", nil
	case GPUDRI:
		if device == "" || renderNodeRe.MatchString(device) {
			return device, nil
		}
		// Card nodes (/dev/dri/card*) allow display control; sessions only get render nodes.
		return "", errors.New("must be a render node like /dev/dri/renderD128")
	case GPUNvidia:
		if device == "" || strings.EqualFold(device, "all") {
			return "", nil
		}
		var ids []string
		seen := map[string]bool{}
		for _, id := range strings.Split(device, ",") {
			id = strings.TrimSpace(id)
			if !nvidiaIDRe.MatchString(id) {
				return "", errors.New("must be all, or GPU indexes or UUIDs separated by commas (e.g. 0,1)")
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		if len(ids) > 16 {
			return "", errors.New("at most 16 GPUs")
		}
		return strings.Join(ids, ","), nil
	}
	return "", fmt.Errorf("unknown GPU kind %q", kind)
}

// RenderNode is the render node of a GPUDRI session.
func (g Graphics) RenderNode() string {
	if g.Device == "" {
		return DefaultRenderNode
	}
	return g.Device
}

// Env is the container environment for g (LinuxServer baseimage-selkies).
func (g Graphics) Env() map[string]string {
	env := map[string]string{}
	switch g.GPU {
	case GPUDRI:
		// One node renders (DRINODE) and encodes (DRI_NODE): frames stay on
		// the GPU between the two (zero-copy VA-API encoding).
		env["DRINODE"] = g.RenderNode()
		env["DRI_NODE"] = g.RenderNode()
	case GPUNvidia:
		// Graphics, video (NVENC) and compute libraries. LinuxServer images
		// set this already; custom images may not.
		env["NVIDIA_DRIVER_CAPABILITIES"] = "all"
	}
	if g.ForceWayland {
		// The init script and Selkies read SELKIES_WAYLAND ahead of
		// PIXELFLUX_WAYLAND, so an image default of either cannot undo it.
		env["PIXELFLUX_WAYLAND"] = "true"
		env["SELKIES_WAYLAND"] = "true"
	}
	return env
}

// Apply adds g's devices to hc. nvidiaRuntime tells whether Docker has the
// NVIDIA runtime registered. It returns the devices that are dropped when
// the host lacks them.
func (g Graphics) Apply(hc *docker.HostConfig, nvidiaRuntime bool) (optional []string) {
	switch g.GPU {
	case GPUDRI:
		// Only the render node: no card node, so no display (KMS) control.
		node := g.RenderNode()
		hc.Devices = append(hc.Devices, docker.DeviceMapping{PathOnHost: node, PathInContainer: node, CgroupPermissions: "rwm"})
	case GPUNvidia:
		// Same as `--gpus all` (or `--gpus device=0,1`).
		req := docker.DeviceRequest{Capabilities: [][]string{{"gpu"}}}
		if g.Device == "" {
			req.Count = -1
		} else {
			req.DeviceIDs = strings.Split(g.Device, ",")
		}
		hc.DeviceRequests = append(hc.DeviceRequests, req)
		hc.Devices = append(hc.Devices, docker.DeviceMapping{PathOnHost: NvidiaModeset, PathInContainer: NvidiaModeset, CgroupPermissions: "rwm"})
		optional = append(optional, NvidiaModeset)
		// LinuxServer runs NVIDIA images with `--runtime nvidia --gpus all`.
		// `--gpus` alone works through the toolkit's hook, so the runtime is
		// only named when Docker has it.
		if nvidiaRuntime {
			hc.Runtime = NvidiaRuntime
		}
	}
	return optional
}

// missingDevice reports whether err is Docker failing to start a container
// because the device node path does not exist on the host.
func missingDevice(err error, path string) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "error gathering device information") && strings.Contains(msg, `"`+path+`"`)
}

// explain turns Docker's errors about missing GPU support into messages an
// administrator can act on.
func (g Graphics) explain(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch g.GPU {
	case GPUDRI:
		if missingDevice(err, g.RenderNode()) {
			return fmt.Errorf("GPU render node %s does not exist on the Docker host; pick another in the workspace's Graphics settings: %w", g.RenderNode(), err)
		}
	case GPUNvidia:
		switch {
		case strings.Contains(msg, "could not select device driver"):
			return fmt.Errorf("the Docker host cannot provide NVIDIA GPUs; install the NVIDIA Container Toolkit and restart Docker: %w", err)
		case strings.Contains(msg, "unknown device"):
			return fmt.Errorf("NVIDIA GPU %s is not on the Docker host: %w", g.Device, err)
		case strings.Contains(msg, "unknown or invalid runtime name"):
			return fmt.Errorf("the NVIDIA runtime disappeared from Docker; launch again: %w", err)
		}
	}
	return err
}

// HasRuntime reports whether Docker has the OCI runtime name registered. The
// answer is cached for a minute.
func (d *Driver) HasRuntime(ctx context.Context, name string) (bool, error) {
	d.infoMu.Lock()
	defer d.infoMu.Unlock()
	if d.runtimes == nil || time.Since(d.runtimesAt) > time.Minute {
		info, err := d.dc.Info(ctx)
		if err != nil {
			return false, err
		}
		d.runtimes = map[string]bool{}
		for k := range info.Runtimes {
			d.runtimes[k] = true
		}
		d.runtimesAt = time.Now()
	}
	return d.runtimes[name], nil
}
