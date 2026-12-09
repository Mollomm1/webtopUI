package storage

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCatalog(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range Kinds {
		if seen[k.Kind] {
			t.Errorf("duplicate kind %s", k.Kind)
		}
		seen[k.Kind] = true
		if k.Label == "" || k.Description == "" || k.RcloneType == "" {
			t.Errorf("%s: label, description and rclone type are required", k.Kind)
		}
		if k.OAuth != nil && (k.OAuth.AuthURL == "" || k.OAuth.TokenURL == "" || !k.OAuth.PKCE) {
			t.Errorf("%s: incomplete OAuth spec", k.Kind)
		}
		for _, fields := range [][]Field{k.ProviderFields, k.MappingFields} {
			keys := map[string]bool{}
			for _, f := range fields {
				if keys[f.Key] {
					t.Errorf("%s: duplicate field %s", k.Kind, f.Key)
				}
				keys[f.Key] = true
				switch f.Type {
				case FieldString, FieldPassword, FieldBool, FieldTextarea:
				case FieldSelect:
					if len(f.Options) == 0 {
						t.Errorf("%s.%s: select without options", k.Kind, f.Key)
					}
				default:
					t.Errorf("%s.%s: unknown type %q", k.Kind, f.Key, f.Type)
				}
				if f.Secret != (f.Type == FieldPassword) {
					t.Errorf("%s.%s: secret fields are exactly the password fields", k.Kind, f.Key)
				}
				if f.Label == "" {
					t.Errorf("%s.%s: no label", k.Kind, f.Key)
				}
			}
		}
	}
	for _, want := range []string{"s3", "webdav", "nextcloud", "gdrive", "onedrive", "dropbox"} {
		if _, ok := LookupKind(want); !ok {
			t.Errorf("kind %s missing", want)
		}
	}
	if _, ok := LookupKind("ftp"); ok {
		t.Error("LookupKind(ftp) found something")
	}
	gd, _ := LookupKind("gdrive")
	if gd.RcloneType != "drive" || gd.OAuth.AuthParams["access_type"] != "offline" || gd.OAuth.AuthParams["prompt"] != "consent" {
		t.Errorf("gdrive: %+v", gd.OAuth)
	}
	b, err := json.Marshal(gd)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"rclone_type":"drive"`, `"provider_fields":`, `"mapping_fields":`, `"auth_url":`, `"token_url":`, `"auth_params":`, `"required":true`, `"secret":true`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("JSON lacks %s: %s", key, b)
		}
	}
}

func TestValidateProvider(t *testing.T) {
	cases := []struct {
		name          string
		kind          string
		cfg, secrets  map[string]string
		keep          bool
		want          []string // keys with errors
		wantSubstring string
	}{
		{name: "unknown kind", kind: "ftp", want: []string{"kind"}},
		{name: "s3 minimal", kind: "s3", cfg: map[string]string{"provider": "AWS"}},
		{name: "s3 full", kind: "s3", cfg: map[string]string{"provider": "Minio", "endpoint": "http://minio:9000", "region": "us-east-1", "force_path_style": "true"},
			secrets: map[string]string{"access_key_id": "AK", "secret_access_key": "SK"}},
		{name: "s3 provider required", kind: "s3", want: []string{"provider"}},
		{name: "s3 bad select", kind: "s3", cfg: map[string]string{"provider": "Backblaze"}, want: []string{"provider"}},
		{name: "s3 bad bool", kind: "s3", cfg: map[string]string{"provider": "AWS", "force_path_style": "yes"}, want: []string{"force_path_style"}},
		{name: "s3 bad endpoint", kind: "s3", cfg: map[string]string{"provider": "Other", "endpoint": "minio:9000"}, want: []string{"endpoint"}},
		{name: "s3 endpoint with credentials", kind: "s3", cfg: map[string]string{"provider": "Other", "endpoint": "https://a:b@minio"}, want: []string{"endpoint"}},
		{name: "s3 half key pair", kind: "s3", cfg: map[string]string{"provider": "AWS"}, secrets: map[string]string{"access_key_id": "AK"}, want: []string{"secret_access_key"}},
		{name: "s3 half key pair kept", kind: "s3", cfg: map[string]string{"provider": "AWS"}, secrets: map[string]string{"access_key_id": "AK"}, keep: true},
		{name: "secret in cfg", kind: "s3", cfg: map[string]string{"provider": "AWS", "secret_access_key": "SK"}, want: []string{"secret_access_key"}, wantSubstring: "secret"},
		{name: "plain in secrets", kind: "s3", cfg: map[string]string{"provider": "AWS"}, secrets: map[string]string{"region": "x"}, want: []string{"region"}},
		{name: "unknown field", kind: "s3", cfg: map[string]string{"provider": "AWS", "bucket": "b"}, want: []string{"bucket"}, wantSubstring: "unknown"},
		{name: "newline", kind: "s3", cfg: map[string]string{"provider": "AWS", "region": "us\nx"}, want: []string{"region"}},
		{name: "leading space", kind: "s3", cfg: map[string]string{"provider": "AWS", "region": " us"}, want: []string{"region"}},
		{name: "webdav", kind: "webdav", cfg: map[string]string{"vendor": "owncloud", "url": "https://dav.example.com/x"}},
		{name: "webdav bad url", kind: "webdav", cfg: map[string]string{"vendor": "other", "url": "ftp://x"}, want: []string{"url"}},
		{name: "nextcloud empty", kind: "nextcloud"},
		{name: "gdrive", kind: "gdrive", cfg: map[string]string{"client_id": "id"}, secrets: map[string]string{"client_secret": "s"}},
		{name: "gdrive missing secret", kind: "gdrive", cfg: map[string]string{"client_id": "id"}, want: []string{"client_secret"}},
		{name: "gdrive kept secret", kind: "gdrive", cfg: map[string]string{"client_id": "id"}, keep: true},
		{name: "gdrive cleared secret", kind: "gdrive", cfg: map[string]string{"client_id": "id"}, secrets: map[string]string{"client_secret": ""}, keep: true, want: []string{"client_secret"}},
		{name: "onedrive missing id", kind: "onedrive", secrets: map[string]string{"client_secret": "s"}, want: []string{"client_id"}},
		{name: "dropbox", kind: "dropbox", cfg: map[string]string{"client_id": "id"}, secrets: map[string]string{"client_secret": "pass with spaces "}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ValidateProvider(c.kind, c.cfg, c.secrets, c.keep)
			checkErrs(t, got, c.want, c.wantSubstring)
		})
	}
}

func TestValidateMapping(t *testing.T) {
	cases := []struct {
		name         string
		kind         string
		cfg, secrets map[string]string
		keep         bool
		want         []string
	}{
		{name: "s3", kind: "s3", cfg: map[string]string{"bucket": "data", "path": "users/{username}"}},
		{name: "s3 own keys", kind: "s3", cfg: map[string]string{"bucket": "data"}, secrets: map[string]string{"access_key_id": "a", "secret_access_key": "b"}},
		{name: "s3 half keys", kind: "s3", cfg: map[string]string{"bucket": "data"}, secrets: map[string]string{"secret_access_key": "b"}, want: []string{"access_key_id"}},
		{name: "s3 no bucket", kind: "s3", want: []string{"bucket"}},
		{name: "s3 bucket with path", kind: "s3", cfg: map[string]string{"bucket": "data/users"}, want: []string{"bucket"}},
		{name: "path traversal", kind: "s3", cfg: map[string]string{"bucket": "data", "path": "users/../admin"}, want: []string{"path"}},
		{name: "path dot", kind: "dropbox", cfg: map[string]string{"path": "./x"}, want: []string{"path"}},
		{name: "webdav", kind: "webdav", cfg: map[string]string{"url": "https://dav.example.com/", "user": "{username}"}, secrets: map[string]string{"pass": "p"}},
		{name: "webdav url template", kind: "webdav", cfg: map[string]string{"url": "https://{attr:dav_host}/dav"}},
		{name: "webdav url left to provider", kind: "webdav"},
		{name: "webdav bad url", kind: "webdav", cfg: map[string]string{"url": "dav.example.com"}, want: []string{"url"}},
		{name: "nextcloud", kind: "nextcloud", cfg: map[string]string{"user": "alice"}, secrets: map[string]string{"pass": "app-pass"}},
		{name: "nextcloud missing", kind: "nextcloud", want: []string{"user", "pass"}},
		{name: "nextcloud kept pass", kind: "nextcloud", cfg: map[string]string{"user": "alice"}, keep: true},
		{name: "gdrive", kind: "gdrive", cfg: map[string]string{"root_folder_id": "1AbC_d-e"}},
		{name: "gdrive url as folder", kind: "gdrive", cfg: map[string]string{"root_folder_id": "https://drive.google.com/drive/folders/1AbC"}, want: []string{"root_folder_id"}},
		{name: "onedrive", kind: "onedrive", cfg: map[string]string{"drive_id": "b!x", "drive_type": "business"}},
		{name: "onedrive bad type", kind: "onedrive", cfg: map[string]string{"drive_type": "cloud"}, want: []string{"drive_type"}},
		{name: "dropbox client fields are provider-only", kind: "dropbox", cfg: map[string]string{"client_id": "x"}, want: []string{"client_id"}},
		{name: "too long", kind: "dropbox", cfg: map[string]string{"path": strings.Repeat("a", maxValueLen+1)}, want: []string{"path"}},
		{name: "invalid utf8", kind: "dropbox", cfg: map[string]string{"path": "a\xffb"}, want: []string{"path"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			checkErrs(t, ValidateMapping(c.kind, c.cfg, c.secrets, c.keep), c.want, "")
		})
	}
}

func checkErrs(t *testing.T, got map[string]string, want []string, substring string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("errors = %v, want keys %v", got, want)
	}
	for _, k := range want {
		if got[k] == "" {
			t.Fatalf("errors = %v, want keys %v", got, want)
		}
		if substring != "" && !strings.Contains(got[k], substring) {
			t.Errorf("%s: %q lacks %q", k, got[k], substring)
		}
	}
}
