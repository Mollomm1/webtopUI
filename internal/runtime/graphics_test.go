package runtime

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"webtopui/internal/docker"
)

func TestNormalizeGPUDevice(t *testing.T) {
	cases := []struct {
		kind, in, want string
		ok             bool
	}{
		{GPUNone, "/dev/dri/renderD128", "", true}, // dropped
		{GPUDRI, "", "", true},
		{GPUDRI, " /dev/dri/renderD129 ", "/dev/dri/renderD129", true},
		{GPUDRI, "/dev/dri/card0", "", false}, // card nodes give display control
		{GPUDRI, "/dev/dri", "", false},
		{GPUDRI, "/dev/dri/renderD128/../card0", "", false},
		{GPUDRI, "/dev/sda", "", false},
		{GPUNvidia, "", "", true},
		{GPUNvidia, "ALL", "", true},
		{GPUNvidia, "0", "0", true},
		{GPUNvidia, "0, 1,0", "0,1", true},
		{GPUNvidia, "GPU-3b8e4f5a-1c2d-4e5f-8a9b-0c1d2e3f4a5b", "GPU-3b8e4f5a-1c2d-4e5f-8a9b-0c1d2e3f4a5b", true},
		{GPUNvidia, "MIG-GPU-3b8e4f5a/1/0", "MIG-GPU-3b8e4f5a/1/0", true},
		{GPUNvidia, "all,0", "", false},
		{GPUNvidia, "0;rm -rf /", "", false},
		{GPUNvidia, "/dev/nvidia0", "", false},
		{"amd", "", "", false},
	}
	for _, c := range cases {
		got, err := NormalizeGPUDevice(c.kind, c.in)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("NormalizeGPUDevice(%q, %q) = %q, %v; want %q, ok=%v", c.kind, c.in, got, err, c.want, c.ok)
		}
	}
	if !ValidGPU(GPUNone) || !ValidGPU(GPUDRI) || !ValidGPU(GPUNvidia) || ValidGPU("") || ValidGPU("intel") {
		t.Error("ValidGPU")
	}
}

func TestGraphicsEnv(t *testing.T) {
	cases := []struct {
		g    Graphics
		want map[string]string
	}{
		{Graphics{GPU: GPUNone}, map[string]string{}},
		{Graphics{GPU: GPUDRI}, map[string]string{"DRINODE": DefaultRenderNode, "DRI_NODE": DefaultRenderNode}},
		{Graphics{GPU: GPUDRI, Device: "/dev/dri/renderD129", ForceWayland: true}, map[string]string{
			"DRINODE": "/dev/dri/renderD129", "DRI_NODE": "/dev/dri/renderD129",
			"PIXELFLUX_WAYLAND": "true", "SELKIES_WAYLAND": "true"}},
		{Graphics{GPU: GPUNvidia, Device: "0"}, map[string]string{"NVIDIA_DRIVER_CAPABILITIES": "all"}},
		{Graphics{GPU: GPUNone, ForceWayland: true}, map[string]string{"PIXELFLUX_WAYLAND": "true", "SELKIES_WAYLAND": "true"}},
	}
	for _, c := range cases {
		if got := c.g.Env(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: Env() = %v, want %v", c.g, got, c.want)
		}
	}
}

func TestGraphicsApply(t *testing.T) {
	// No GPU: the host config is untouched.
	var hc docker.HostConfig
	if opt := (Graphics{GPU: GPUNone, ForceWayland: true}).Apply(&hc, true); opt != nil || !reflect.DeepEqual(hc, docker.HostConfig{}) {
		t.Errorf("none: %+v, optional %v", hc, opt)
	}

	// DRI: only the render node, at the same path.
	hc = docker.HostConfig{}
	if opt := (Graphics{GPU: GPUDRI, Device: "/dev/dri/renderD129"}).Apply(&hc, true); opt != nil {
		t.Errorf("dri optional = %v", opt)
	}
	want := []docker.DeviceMapping{{PathOnHost: "/dev/dri/renderD129", PathInContainer: "/dev/dri/renderD129", CgroupPermissions: "rwm"}}
	if !reflect.DeepEqual(hc.Devices, want) || hc.DeviceRequests != nil || hc.Runtime != "" {
		t.Errorf("dri: %+v", hc)
	}

	// NVIDIA, every GPU, runtime registered: --runtime nvidia --gpus all --device /dev/nvidia-modeset.
	hc = docker.HostConfig{}
	opt := (Graphics{GPU: GPUNvidia}).Apply(&hc, true)
	if !reflect.DeepEqual(opt, []string{NvidiaModeset}) {
		t.Errorf("nvidia optional = %v", opt)
	}
	if hc.Runtime != NvidiaRuntime || len(hc.DeviceRequests) != 1 || hc.DeviceRequests[0].Count != -1 ||
		hc.DeviceRequests[0].DeviceIDs != nil || !reflect.DeepEqual(hc.DeviceRequests[0].Capabilities, [][]string{{"gpu"}}) {
		t.Errorf("nvidia all: %+v", hc)
	}
	if len(hc.Devices) != 1 || hc.Devices[0].PathOnHost != NvidiaModeset {
		t.Errorf("nvidia devices: %+v", hc.Devices)
	}

	// NVIDIA, chosen GPUs, no runtime registered: --gpus device=0,1 only.
	hc = docker.HostConfig{}
	(Graphics{GPU: GPUNvidia, Device: "0,1"}).Apply(&hc, false)
	if hc.Runtime != "" || hc.DeviceRequests[0].Count != 0 || !reflect.DeepEqual(hc.DeviceRequests[0].DeviceIDs, []string{"0", "1"}) {
		t.Errorf("nvidia ids: %+v", hc)
	}
	if got := withoutDevice(hc.Devices, NvidiaModeset); len(got) != 0 {
		t.Errorf("withoutDevice = %v", got)
	}
}

func TestGraphicsExplain(t *testing.T) {
	// Messages as the Docker daemon returns them (Docker 29).
	missingNode := &docker.APIError{Status: 500, Message: `error gathering device information while adding custom device "/dev/dri/renderD129": no such file or directory`}
	missingModeset := &docker.APIError{Status: 500, Message: `error gathering device information while adding custom device "/dev/nvidia-modeset": no such file or directory`}
	noToolkit := &docker.APIError{Status: 500, Message: `could not select device driver "" with capabilities: [[gpu]]`}

	dri := Graphics{GPU: GPUDRI, Device: "/dev/dri/renderD129"}
	if err := dri.explain(missingNode); !strings.Contains(err.Error(), "render node /dev/dri/renderD129 does not exist") || !errors.Is(err, missingNode) {
		t.Errorf("dri: %v", err)
	}
	nv := Graphics{GPU: GPUNvidia}
	if err := nv.explain(noToolkit); !strings.Contains(err.Error(), "NVIDIA Container Toolkit") || !errors.Is(err, noToolkit) {
		t.Errorf("nvidia: %v", err)
	}
	other := errors.New("boom")
	if err := nv.explain(other); err != other {
		t.Errorf("unrelated error changed: %v", err)
	}
	if (Graphics{GPU: GPUNone}).explain(nil) != nil {
		t.Error("nil error")
	}

	if !missingDevice(missingModeset, NvidiaModeset) || missingDevice(missingNode, NvidiaModeset) || missingDevice(nil, NvidiaModeset) {
		t.Error("missingDevice")
	}
}
