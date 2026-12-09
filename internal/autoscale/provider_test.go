package autoscale

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestKinds(t *testing.T) {
	if len(Kinds) != 2 || Kinds[0].Kind != KindHetzner || Kinds[1].Kind != KindProxmox {
		t.Fatalf("Kinds = %v", Kinds)
	}
	if k, ok := LookupKind(KindProxmox); !ok || k != &Kinds[1] {
		t.Error("LookupKind(proxmox)")
	}
	if _, ok := LookupKind("aws"); ok {
		t.Error("LookupKind(aws)")
	}
	b, err := json.Marshal(Kinds)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, k := range decoded {
		for _, key := range []string{"kind", "label", "description", "fields"} {
			if _, ok := k[key]; !ok {
				t.Errorf("kind JSON lacks %q", key)
			}
		}
		for _, f := range k["fields"].([]any) {
			field := f.(map[string]any)
			for _, key := range []string{"key", "label", "type", "required", "secret"} {
				if _, ok := field[key]; !ok {
					t.Errorf("field %v lacks %q", field["key"], key)
				}
			}
		}
	}
	types := map[string]bool{FieldString: true, FieldInt: true, FieldBool: true, FieldPassword: true,
		FieldTextarea: true, FieldSelect: true, FieldList: true}
	for _, k := range Kinds {
		for _, f := range k.Fields {
			if !types[f.Type] || f.Secret != (f.Type == FieldPassword) {
				t.Errorf("%s.%s: type %q secret %v", k.Kind, f.Key, f.Type, f.Secret)
			}
		}
	}
	if !strings.Contains(string(b), `"default":false`) || !strings.Contains(string(b), `"default":"ubuntu-24.04"`) {
		t.Errorf("defaults missing from %s", b)
	}
}

func TestValidate(t *testing.T) {
	hz := func(over map[string]any) map[string]any {
		c := map[string]any{"server_type": "cx32", "location": "fsn1"}
		for k, v := range over {
			c[k] = v
		}
		return c
	}
	pve := func(over map[string]any) map[string]any {
		c := map[string]any{"url": "https://pve:8006", "token_id": "root@pam!webtopui", "node": "pve", "template_vmid": float64(9000)}
		for k, v := range over {
			c[k] = v
		}
		return c
	}
	hzSecret := map[string]string{"token": "t"}
	pveSecret := map[string]string{"token_secret": "s"}
	cases := []struct {
		name    string
		kind    string
		cfg     map[string]any
		secrets map[string]string
		keep    bool
		want    map[string]string // field → message substring
	}{
		{"hetzner minimal", KindHetzner, hz(nil), hzSecret, false, nil},
		{"hetzner full", KindHetzner, hz(map[string]any{"image": "debian-12", "ssh_keys": []any{"a b", float64(5)},
			"networks": "1, 2", "firewalls": []any{"3"}, "api_url": "http://127.0.0.1:1/v1"}), hzSecret, false, nil},
		{"unknown kind", "aws", nil, nil, false, map[string]string{"kind": "unknown provider kind"}},
		{"missing", KindHetzner, map[string]any{}, nil, false,
			map[string]string{"token": "is required", "server_type": "is required", "location": "is required"}},
		{"keep secrets", KindHetzner, hz(nil), nil, true, nil},
		{"cleared secret", KindHetzner, hz(nil), map[string]string{"token": ""}, true, map[string]string{"token": "is required"}},
		{"secret in config", KindHetzner, hz(map[string]any{"token": "x"}), hzSecret, false,
			map[string]string{"token": "is a secret"}},
		{"plain field in secrets", KindHetzner, hz(nil), map[string]string{"token": "t", "location": "x"}, false,
			map[string]string{"location": "is not a secret"}},
		{"unknown field", KindHetzner, hz(map[string]any{"region": "x"}), hzSecret, false,
			map[string]string{"region": "unknown field"}},
		{"bad ids", KindHetzner, hz(map[string]any{"networks": "net-1", "firewalls": "0"}), hzSecret, false,
			map[string]string{"networks": "not an ID", "firewalls": "not an ID"}},
		{"bad url", KindHetzner, hz(map[string]any{"api_url": "ftp://x"}), hzSecret, false, map[string]string{"api_url": "URL"}},
		{"wrong types", KindHetzner, hz(map[string]any{"server_type": float64(3), "ssh_keys": map[string]any{}}), hzSecret, false,
			map[string]string{"server_type": "must be a string", "ssh_keys": "list"}},
		{"spaces and newlines", KindHetzner, hz(map[string]any{"location": " fsn1", "image": "a\nb"}), hzSecret, false,
			map[string]string{"location": "spaces", "image": "control characters"}},
		{"proxmox minimal", KindProxmox, pve(nil), pveSecret, false, nil},
		{"proxmox full", KindProxmox, pve(map[string]any{"full_clone": false, "storage": "local-lvm", "pool": "webtop",
			"cores": "4", "memory_mb": float64(8192), "insecure_skip_verify": "true", "template_vmid": "9000"}), pveSecret, false, nil},
		{"proxmox invalid", KindProxmox, pve(map[string]any{"token_id": "root!x", "node": "pve/1", "template_vmid": float64(12.5),
			"cores": float64(0), "memory_mb": "lots", "full_clone": "yes", "storage": "a b", "ca_cert": "not pem"}), pveSecret, false,
			map[string]string{"token_id": "user@realm!name", "node": "node name", "template_vmid": "whole number",
				"cores": "between 1 and 512", "memory_mb": "whole number", "full_clone": "true or false", "storage": "storage ID",
				"ca_cert": "PEM certificate"}},
		{"proxmox vmid range", KindProxmox, pve(map[string]any{"template_vmid": float64(99)}), pveSecret, false,
			map[string]string{"template_vmid": "between 100"}},
		{"textarea newlines ok", KindProxmox, pve(map[string]any{"ca_cert": "-----BEGIN CERTIFICATE-----\r\nAAAA\r\n-----END CERTIFICATE-----\r\n"}),
			pveSecret, false, map[string]string{"ca_cert": "invalid certificate"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Validate(tc.kind, tc.cfg, tc.secrets, tc.keep)
			if len(got) != len(tc.want) {
				t.Fatalf("Validate = %v, want keys of %v", got, tc.want)
			}
			for k, sub := range tc.want {
				if !strings.Contains(got[k], sub) {
					t.Errorf("%s: %q, want %q", k, got[k], sub)
				}
			}
		})
	}
}

func TestNew(t *testing.T) {
	_, err := New(KindHetzner, map[string]any{"location": "fsn1"}, nil, nil)
	if err == nil || err.Error() != "autoscale: invalid hetzner configuration: server_type is required; token is required" {
		t.Errorf("New = %v", err)
	}
	if _, err := New("aws", nil, nil, nil); err == nil {
		t.Error("unknown kind accepted")
	}
	p, err := New(KindHetzner, map[string]any{"server_type": "cx32", "location": "fsn1"}, map[string]string{"token": "t"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := p.(*hetzner)
	if h.base != hetznerAPI || h.image != "ubuntu-24.04" || h.hc.Timeout.Seconds() != 30 || h.hc.CheckRedirect == nil {
		t.Errorf("hetzner defaults: %+v", h)
	}
	p, err = New(KindProxmox, map[string]any{"url": "https://pve:8006/api2/json/", "token_id": "a@pve!b", "node": "n1",
		"template_vmid": float64(9000)}, map[string]string{"token_secret": "s"}, &http.Client{})
	if err != nil {
		t.Fatal(err)
	}
	px := *p.(*proxmox)
	if px.now == nil {
		t.Error("no clock")
	}
	px.now = nil // funcs never compare equal
	want := proxmox{hc: px.hc, base: "https://pve:8006/api2/json", auth: "PVEAPIToken=a@pve!b=s", node: "n1", template: 9000,
		full: true, poll: px.poll}
	if !reflect.DeepEqual(px, want) {
		t.Errorf("proxmox = %+v", px)
	}
}
