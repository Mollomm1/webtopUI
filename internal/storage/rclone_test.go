package storage

import (
	"strings"
	"testing"
)

func TestRevealRcloneVectors(t *testing.T) {
	// Produced by `rclone obscure` (rclone v1.76.0).
	vectors := map[string]string{
		"0WDJX0ZvRrdvPklenbzYQ5sA8jQvQzO_1F6r10EogQ": `p4ss w0rd/é"#;`,
		"B1bo_hLr2daEGZhFGSqUNIoAYjepqQ":             "secret",
		"IO1IqPceKsb1zp2rcQxJvA":                     "",
	}
	for obscured, plain := range vectors {
		got, err := Reveal(obscured)
		if err != nil || got != plain {
			t.Errorf("Reveal(%s) = %q, %v; want %q", obscured, got, err, plain)
		}
	}
	for _, bad := range []string{"", "short", "not base64!", "AAAA"} {
		if _, err := Reveal(bad); err == nil {
			t.Errorf("Reveal(%q) succeeded", bad)
		}
	}
}

func TestObscureRoundTrip(t *testing.T) {
	for _, plain := range []string{"", "hunter2", "p4ss w0rd/é\"#;`", strings.Repeat("x", 100)} {
		o1, err := Obscure(plain)
		if err != nil {
			t.Fatal(err)
		}
		o2, _ := Obscure(plain)
		if o1 == o2 {
			t.Errorf("Obscure(%q) is not randomized", plain)
		}
		if strings.ContainsAny(o1, "+/=") {
			t.Errorf("Obscure(%q) = %s is not unpadded URL-safe base64", plain, o1)
		}
		if got, err := Reveal(o1); err != nil || got != plain {
			t.Errorf("Reveal(Obscure(%q)) = %q, %v", plain, got, err)
		}
	}
	// `rclone reveal` printed the plain text of this output of Obscure.
	if got, _ := Reveal("62QLTOd2JTt3ljX-kgpV1MMZZLs_JTdbEKj5GP6vdfc"); got != "p4ss w0rd/é\"#;`" {
		t.Errorf("got %q", got)
	}
}

// confLines returns the remote's settings, checking the section header.
func confLines(t *testing.T, conf string) map[string]string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(conf, "\n"), "\n")
	if lines[0] != "[remote]" {
		t.Fatalf("first line %q", lines[0])
	}
	out := map[string]string{}
	for _, l := range lines[1:] {
		k, v, ok := strings.Cut(l, " = ")
		if !ok {
			t.Fatalf("bad line %q", l)
		}
		if _, dup := out[k]; dup {
			t.Fatalf("duplicate key %s", k)
		}
		out[k] = unquoteConfValue(v)
	}
	return out
}

func TestConfigS3(t *testing.T) {
	prov := map[string]string{"provider": "Minio", "endpoint": "http://minio:9000", "region": "eu-1", "force_path_style": "true"}
	conf, err := Config("s3", prov, map[string]string{"access_key_id": "PAK", "secret_access_key": "PSK"},
		map[string]string{"bucket": "data", "path": "users/alice"}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	want := "[remote]\ntype = s3\nprovider = Minio\nenv_auth = false\naccess_key_id = PAK\nsecret_access_key = PSK\n" +
		"region = eu-1\nendpoint = http://minio:9000\nforce_path_style = true\nno_check_bucket = true\n"
	if conf != want {
		t.Errorf("got\n%s\nwant\n%s", conf, want)
	}
	// The mapping's keys win; a value rclone would trim or unquote is quoted.
	conf, err = Config("s3", map[string]string{}, map[string]string{"access_key_id": "PAK", "secret_access_key": "PSK"},
		map[string]string{"bucket": "data"}, map[string]string{"access_key_id": "MAK", "secret_access_key": " `MSK "}, "")
	if err != nil {
		t.Fatal(err)
	}
	got := confLines(t, conf)
	if got["provider"] != "AWS" || got["access_key_id"] != "MAK" || got["secret_access_key"] != " `MSK " ||
		!strings.Contains(conf, "secret_access_key = ` `MSK `\n") {
		t.Errorf("got %q", conf)
	}
	if _, ok := got["force_path_style"]; ok {
		t.Error("force_path_style set without a provider setting")
	}
	if got := confLines(t, mustConfig(t, "s3", map[string]string{"endpoint": "https://s3.example"}, nil, map[string]string{"bucket": "b"}, nil, "")); got["provider"] != "Other" {
		t.Errorf("provider = %s", got["provider"])
	}
	if _, err := Config("s3", nil, nil, map[string]string{}, nil, ""); err == nil {
		t.Error("no bucket accepted")
	}
	if _, err := Config("s3", map[string]string{"endpoint": "minio:9000"}, nil, map[string]string{"bucket": "b"}, nil, ""); err == nil {
		t.Error("bad endpoint accepted")
	}
}

func mustConfig(t *testing.T, kind string, p, ps, m, ms map[string]string, token string) string {
	t.Helper()
	c, err := Config(kind, p, ps, m, ms, token)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestConfigWebDAV(t *testing.T) {
	conf := mustConfig(t, "webdav", map[string]string{"vendor": "owncloud", "url": "https://default.example/dav"}, nil,
		map[string]string{"user": "alice"}, map[string]string{"pass": "p w#1 `x"}, "")
	got := confLines(t, conf)
	if got["type"] != "webdav" || got["url"] != "https://default.example/dav" || got["vendor"] != "owncloud" || got["user"] != "alice" {
		t.Errorf("got %q", conf)
	}
	if p, err := Reveal(got["pass"]); err != nil || p != "p w#1 `x" {
		t.Errorf("pass reveals to %q, %v", p, err)
	}
	conf = mustConfig(t, "webdav", nil, nil, map[string]string{"url": "https://mine.example/"}, nil, "")
	if got := confLines(t, conf); got["url"] != "https://mine.example/" || got["vendor"] != "other" || got["pass"] != "" {
		t.Errorf("got %q", conf)
	}
	if _, err := Config("webdav", nil, nil, map[string]string{}, nil, ""); err == nil {
		t.Error("no URL accepted")
	}
	if _, err := Config("webdav", nil, nil, map[string]string{"url": "https://x/\nuser = root"}, nil, ""); err == nil {
		t.Error("line break accepted")
	}
}

func TestConfigNextcloud(t *testing.T) {
	cases := map[string]string{
		"https://cloud.example.com":                                     "https://cloud.example.com/remote.php/dav/files/alice%20b/",
		"https://cloud.example.com/":                                    "https://cloud.example.com/remote.php/dav/files/alice%20b/",
		"https://example.com/nextcloud":                                 "https://example.com/nextcloud/remote.php/dav/files/alice%20b/",
		"https://cloud.example.com/remote.php/dav/files/alice%20b/Work": "https://cloud.example.com/remote.php/dav/files/alice%20b/Work",
	}
	for in, want := range cases {
		conf := mustConfig(t, "nextcloud", map[string]string{"url": in}, nil,
			map[string]string{"user": "alice b"}, map[string]string{"pass": "app"}, "")
		got := confLines(t, conf)
		if got["url"] != want || got["vendor"] != "nextcloud" || got["user"] != "alice b" {
			t.Errorf("%s: got %q", in, conf)
		}
	}
	if _, err := Config("nextcloud", map[string]string{"url": "https://c"}, nil, map[string]string{}, nil, ""); err == nil {
		t.Error("no user accepted")
	}
}

const testToken = `{"access_token":"ya29.a0","token_type":"Bearer","refresh_token":"1//0g","expiry":"2026-12-09T15:00:00Z"}`

func TestConfigOAuth(t *testing.T) {
	prov := map[string]string{"client_id": "cid"}
	ps := map[string]string{"client_secret": "csecret"}
	pretty := "{\n  \"access_token\": \"ya29.a0\",\n  \"token_type\": \"Bearer\",\n  \"refresh_token\": \"1//0g\",\n  \"expiry\": \"2026-12-09T15:00:00Z\"\n}"

	conf := mustConfig(t, "gdrive", prov, ps, map[string]string{"root_folder_id": "1AbC"}, nil, pretty)
	want := "[remote]\ntype = drive\nclient_id = cid\nclient_secret = csecret\nscope = drive\nroot_folder_id = 1AbC\ntoken = " + testToken + "\n"
	if conf != want {
		t.Errorf("gdrive: got\n%s\nwant\n%s", conf, want)
	}
	conf = mustConfig(t, "onedrive", prov, ps, map[string]string{"drive_id": "b!x", "drive_type": "business"}, nil, testToken)
	want = "[remote]\ntype = onedrive\nclient_id = cid\nclient_secret = csecret\ndrive_id = b!x\ndrive_type = business\ntoken = " + testToken + "\n"
	if conf != want {
		t.Errorf("onedrive: got\n%s\nwant\n%s", conf, want)
	}
	conf = mustConfig(t, "dropbox", prov, ps, map[string]string{"path": "Work"}, nil, testToken)
	want = "[remote]\ntype = dropbox\nclient_id = cid\nclient_secret = csecret\ntoken = " + testToken + "\n"
	if conf != want {
		t.Errorf("dropbox: got\n%s\nwant\n%s", conf, want)
	}
	if TokenFromConfig(conf) != testToken {
		t.Errorf("TokenFromConfig = %q", TokenFromConfig(conf))
	}

	for name, c := range map[string]struct {
		kind    string
		p, ps   map[string]string
		m       map[string]string
		token   string
		errPart string
	}{
		"no token":          {"dropbox", prov, ps, nil, "", "not connected"},
		"bad token":         {"dropbox", prov, ps, nil, "{", "invalid"},
		"empty token":       {"dropbox", prov, ps, nil, `{"token_type":"Bearer"}`, "no access"},
		"no client":         {"gdrive", nil, nil, nil, testToken, "client"},
		"onedrive no drive": {"onedrive", prov, ps, map[string]string{}, testToken, "drive_id"},
		"unknown kind":      {"ftp", prov, ps, nil, testToken, "unknown"},
	} {
		if _, err := Config(c.kind, c.p, c.ps, c.m, nil, c.token); err == nil || !strings.Contains(err.Error(), c.errPart) {
			t.Errorf("%s: err = %v, want %q", name, err, c.errPart)
		}
	}
}

func TestConfQuoting(t *testing.T) {
	// Checked against `rclone config dump` (rclone v1.76.0).
	cases := map[string]string{
		"plain # ; = : [x] $HOME":  "plain # ; = : [x] $HOME",
		`"double" and 'single'`:    `"double" and 'single'`,
		`""two`:                    `""two`,
		"mid`tick":                 "mid`tick",
		" lead":                    "` lead`",
		"trail ":                   "`trail `",
		"`tick":                    "``tick`",
		"`":                        "```",
		`"""triple`:                "`\"\"\"triple`",
		"{\"access_token\":\"a\"}": "{\"access_token\":\"a\"}",
	}
	for in, want := range cases {
		if got := quoteConfValue(in); got != want {
			t.Errorf("quote(%q) = %q, want %q", in, got, want)
		}
		if got := unquoteConfValue(quoteConfValue(in)); got != in {
			t.Errorf("unquote(quote(%q)) = %q", in, got)
		}
	}
	for _, bad := range []string{"a\nb", "a\rb", "a\x00b", "a\tb"} {
		c := newConf("webdav")
		c.set("user", bad)
		if _, err := c.result(); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestTokenFromConfig(t *testing.T) {
	conf := "[other]\ntoken = nope\n\n[remote]\n# comment\ntype = drive\ntoken = `" + testToken + "`\n"
	if got := TokenFromConfig(conf); got != testToken {
		t.Errorf("got %q", got)
	}
	if got := TokenFromConfig("[remote]\ntype = s3\n"); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestRemotePath(t *testing.T) {
	cases := []struct {
		kind string
		m    map[string]string
		want string
	}{
		{"s3", map[string]string{"bucket": "data"}, "remote:data"},
		{"s3", map[string]string{"bucket": "data", "path": "/users/alice/"}, "remote:data/users/alice"},
		{"s3", map[string]string{"bucket": "data", "path": "users/../../../etc"}, "remote:data/etc"},
		{"webdav", map[string]string{"url": "https://x"}, "remote:"},
		{"webdav", map[string]string{"path": "Documents/Work"}, "remote:Documents/Work"},
		{"gdrive", map[string]string{"root_folder_id": "1AbC"}, "remote:"},
		{"dropbox", map[string]string{"path": "  Apps//webtop/ "}, "remote:Apps/webtop"},
		{"onedrive", nil, "remote:"},
	}
	for _, c := range cases {
		if got := RemotePath(c.kind, c.m); got != c.want {
			t.Errorf("RemotePath(%s, %v) = %q, want %q", c.kind, c.m, got, c.want)
		}
	}
}
