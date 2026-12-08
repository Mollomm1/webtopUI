package api

import (
	"testing"

	"webtopui/internal/catalog"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

func ptr[T any](v T) *T { return &v }

func TestWorkspaceInputGraphics(t *testing.T) {
	dri := &store.Workspace{ID: "w", GPU: runtime.GPUDRI, GPUDevice: "/dev/dri/renderD129"}
	cases := []struct {
		name      string
		in        workspaceInput
		cur       *store.Workspace
		gpu, dev  string // expected patch values; "-" = left alone
		errorKey  string
		wantWayld *bool
	}{
		{name: "untouched", in: workspaceInput{}, cur: dri, gpu: "-", dev: "-"},
		{name: "enable dri with default node", in: workspaceInput{GPU: ptr("dri")}, cur: &store.Workspace{GPU: "none"}, gpu: "dri", dev: ""},
		{name: "device only keeps the kind", in: workspaceInput{GPUDevice: ptr("/dev/dri/renderD130")}, cur: dri, gpu: "dri", dev: "/dev/dri/renderD130"},
		{name: "kind change drops the old device", in: workspaceInput{GPU: ptr("nvidia")}, cur: dri, gpu: "nvidia", dev: ""},
		{name: "kind change with device", in: workspaceInput{GPU: ptr("nvidia"), GPUDevice: ptr("1, 0")}, cur: dri, gpu: "nvidia", dev: "1,0"},
		{name: "same kind keeps device", in: workspaceInput{GPU: ptr("dri")}, cur: dri, gpu: "dri", dev: "/dev/dri/renderD129"},
		{name: "none clears device", in: workspaceInput{GPU: ptr("none"), GPUDevice: ptr("/dev/dri/renderD129")}, cur: dri, gpu: "none", dev: ""},
		{name: "card node refused", in: workspaceInput{GPUDevice: ptr("/dev/dri/card0")}, cur: dri, errorKey: "gpu_device"},
		{name: "render node for nvidia refused", in: workspaceInput{GPU: ptr("nvidia"), GPUDevice: ptr("/dev/dri/renderD128")}, cur: dri, errorKey: "gpu_device"},
		{name: "unknown kind", in: workspaceInput{GPU: ptr("amd")}, cur: dri, errorKey: "gpu"},
		{name: "wayland", in: workspaceInput{ForceWayland: ptr(true)}, cur: dri, gpu: "-", dev: "-", wantWayld: ptr(true)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, f := c.in.patch(c.cur)
			if c.errorKey != "" {
				if _, ok := f[c.errorKey]; !ok {
					t.Fatalf("want error on %s, got %v", c.errorKey, f)
				}
				return
			}
			if f != nil {
				t.Fatalf("unexpected errors %v", f)
			}
			check := func(field string, got *string, want string) {
				if want == "-" {
					if got != nil {
						t.Errorf("%s = %q, want unchanged", field, *got)
					}
				} else if got == nil || *got != want {
					t.Errorf("%s = %v, want %q", field, got, want)
				}
			}
			check("gpu", p.GPU, c.gpu)
			check("gpu_device", p.GPUDevice, c.dev)
			if c.wantWayld != nil && (p.ForceWayland == nil || *p.ForceWayland != *c.wantWayld) {
				t.Errorf("force_wayland = %v", p.ForceWayland)
			}
		})
	}

	// Creating: the GPU fields are optional, and checked against "none" defaults.
	p, f := workspaceInput{Name: ptr("n"), Image: ptr("lscr.io/linuxserver/webtop:ubuntu-kde"), GPUDevice: ptr("0")}.patch(nil)
	if f != nil || p.GPU == nil || *p.GPU != "none" || *p.GPUDevice != "" {
		t.Errorf("create with a device but no GPU: %v %v", p, f)
	}
}

func TestGraphicsWarnings(t *testing.T) {
	keys := func(w *store.Workspace, e *catalog.Entry, rt *bool) []string {
		var out []string
		for _, x := range graphicsWarnings(w, e, rt) {
			out = append(out, x.Key)
		}
		return out
	}
	mate := &catalog.Entry{ID: "webtop-ubuntu-mate", Wayland: catalog.WaylandNo}
	xfce := &catalog.Entry{ID: "webtop-ubuntu-xfce", Wayland: catalog.WaylandYes}

	if k := keys(&store.Workspace{GPU: "none", Image: "lscr.io/linuxserver/webtop:alpine-xfce"}, nil, nil); k != nil {
		t.Errorf("no GPU: %v", k)
	}
	if k := keys(&store.Workspace{GPU: "dri", Image: "lscr.io/linuxserver/webtop:alpine-xfce"}, nil, nil); k != nil {
		t.Errorf("DRI on Alpine is fine: %v", k)
	}
	if k := keys(&store.Workspace{GPU: "nvidia", Image: "lscr.io/linuxserver/webtop:alpine-xfce"}, nil, ptr(true)); len(k) != 1 || k[0] != warnKeyGPU {
		t.Errorf("NVIDIA on Alpine: %v", k)
	}
	if k := keys(&store.Workspace{GPU: "nvidia", Image: "lscr.io/linuxserver/webtop:ubuntu-kde"}, nil, ptr(false)); len(k) != 1 || k[0] != warnKeyGPU {
		t.Errorf("NVIDIA without runtime: %v", k)
	}
	if k := keys(&store.Workspace{GPU: "nvidia", Image: "lscr.io/linuxserver/webtop:ubuntu-kde"}, nil, nil); k != nil {
		t.Errorf("NVIDIA, runtime unknown: %v", k)
	}
	if k := keys(&store.Workspace{ForceWayland: true, Image: "x"}, mate, nil); len(k) != 1 || k[0] != warnKeyWayland {
		t.Errorf("Wayland on an X11-only flavor: %v", k)
	}
	if k := keys(&store.Workspace{ForceWayland: true, Image: "x"}, xfce, nil); k != nil {
		t.Errorf("Wayland on a Wayland flavor: %v", k)
	}
	if k := keys(&store.Workspace{ForceWayland: false, Image: "x"}, mate, nil); k != nil {
		t.Errorf("no Wayland: %v", k)
	}
}
