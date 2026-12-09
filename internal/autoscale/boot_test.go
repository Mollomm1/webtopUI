package autoscale

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// hostile are values that break naive quoting in shell, YAML, JSON or sed.
var hostile = []string{
	"$(rm -rf /)", "`id`", "'", "it's", `"quoted"`, `back\slash`, `a\"b`, `\\`, `\n literal`,
	`x","t":"evil`, `"}}`, "a=b=c", " leading and trailing ", "${HOME}", "*", "; reboot", "|| true",
	"& < > &amp;", "%s %n", "é ✓ 漢字", "#not-a-comment",
}

func hostilePayload() BootPayload {
	env := map[string]string{"m": `"evil manager"`, "t": "evil-token", "EMPTY": ""}
	for i, v := range hostile {
		env["V"+string(rune('A'+i))] = v
	}
	return BootPayload{
		Manager: "https://webtop.example.com:8443/agent?x=1&y='2'",
		Token:   `wtj_A1b2"C3\d4'$(x)` + "`y`",
		Image:   "registry.example.com:5000/org/webtopui@sha256:0123abcd",
		Env:     env,
	}
}

func TestBootPayloadRoundTrip(t *testing.T) {
	cases := []BootPayload{
		{Manager: "https://m.example.com", Token: "tok"},
		{Manager: "https://m.example.com", Token: "tok", Image: "webtopui:1.2.3"},
		{Manager: "m:443", Token: "t", Env: map[string]string{"A": "1"}},
		hostilePayload(),
	}
	for _, p := range cases {
		s := p.Encode()
		if strings.ContainsAny(s, "\n\r ") {
			t.Errorf("Encode has white space: %q", s)
		}
		raw, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			t.Fatalf("Encode is not std base64: %v", err)
		}
		if strings.Contains(string(raw), "\\u00") || strings.HasSuffix(string(raw), "\n") {
			t.Errorf("Encode is not compact: %s", raw)
		}
		for _, in := range []string{s, " " + s[:10] + "\n" + s[10:] + "\n", strings.TrimRight(s, "=")} {
			got, err := DecodeBootPayload(in)
			if err != nil {
				t.Fatalf("DecodeBootPayload(%q): %v", in, err)
			}
			if !reflect.DeepEqual(got, p) {
				t.Errorf("round trip:\n got %+v\nwant %+v", got, p)
			}
		}
	}
	if s := (BootPayload{Manager: "m", Token: "t"}).Encode(); s != base64.StdEncoding.EncodeToString([]byte(`{"m":"m","t":"t"}`)) {
		t.Errorf("Encode = %s", s)
	}
	for _, bad := range []string{"", "!!!", base64.StdEncoding.EncodeToString([]byte("{")),
		base64.StdEncoding.EncodeToString([]byte(`{"m":"x"}`))} {
		if _, err := DecodeBootPayload(bad); err == nil {
			t.Errorf("DecodeBootPayload(%q) accepted", bad)
		}
	}
}

func TestBootPayloadValidate(t *testing.T) {
	ok := BootPayload{Manager: "https://m", Token: "t"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := hostilePayload().Validate(); err != nil {
		t.Fatalf("hostile but valid payload: %v", err)
	}
	for name, p := range map[string]BootPayload{
		"no manager":       {Token: "t"},
		"no token":         {Manager: "m"},
		"token newline":    {Manager: "m", Token: "a\nb"},
		"manager space":    {Manager: "m x", Token: "t"},
		"image option":     {Manager: "m", Token: "t", Image: "--privileged"},
		"image subst":      {Manager: "m", Token: "t", Image: "$(touch x)"},
		"env name":         {Manager: "m", Token: "t", Env: map[string]string{"A-B": "x"}},
		"env reserved":     {Manager: "m", Token: "t", Env: map[string]string{envJoinToken: "x"}},
		"env newline":      {Manager: "m", Token: "t", Env: map[string]string{"A": "x\nB=y"}},
		"env line sep":     {Manager: "m", Token: "t", Env: map[string]string{"A": "x "}},
		"env invalid utf8": {Manager: "m", Token: "t", Env: map[string]string{"A": "\xff"}},
	} {
		if err := p.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func needShell(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"sh", "sed", "grep", "base64", "tr"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available", tool)
		}
	}
}

func TestShellQuote(t *testing.T) {
	needShell(t)
	vals := append([]string{"", "plain", "a b", "line1\nline2", "tab\there", "'''", "\\'"}, hostile...)
	for _, v := range vals {
		out, err := exec.Command("sh", "-c", "printf %s "+shellQuote(v)).Output()
		if err != nil {
			t.Fatalf("sh with %q: %v", v, err)
		}
		if string(out) != v {
			t.Errorf("shellQuote(%q) gave %q back", v, out)
		}
	}
	if got := shellQuote("a\x00b"); got != "'ab'" {
		t.Errorf("NUL not dropped: %q", got)
	}
}

// cloudFile is a write_files entry of user data.
type cloudFile struct {
	perm    string
	content string
}

func parseUserData(t *testing.T, ud string) map[string]cloudFile {
	t.Helper()
	files := map[string]cloudFile{}
	var path string
	var f cloudFile
	for _, line := range strings.Split(ud, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "- path: "):
			path = strings.TrimPrefix(line, "- path: ")
		case strings.HasPrefix(line, "permissions: "):
			f.perm = strings.Trim(strings.TrimPrefix(line, "permissions: "), "'")
		case strings.HasPrefix(line, "content: "):
			b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(line, "content: "))
			if err != nil {
				t.Fatalf("content of %s: %v", path, err)
			}
			f.content = string(b)
			files[path] = f
			f = cloudFile{}
		}
	}
	return files
}

func TestUserData(t *testing.T) {
	p := hostilePayload()
	ud := UserData(p)
	if !strings.HasPrefix(ud, "#cloud-config\n") {
		t.Fatalf("no #cloud-config header:\n%s", ud)
	}
	if strings.Contains(ud, p.Token) || strings.Contains(ud, "wtj_") {
		t.Error("the join token is in the user data in clear text")
	}
	if !strings.Contains(ud, "runcmd:\n  - [sh, "+startScriptPath+"]\n") {
		t.Errorf("no runcmd for the start script:\n%s", ud)
	}
	files := parseUserData(t, ud)
	env, ok := files[agentEnvFile]
	if !ok || env.perm != "0600" {
		t.Fatalf("env file missing or not 0600: %+v", files)
	}
	if env.content != envFile(p) {
		t.Errorf("env file:\n%s", env.content)
	}
	if !strings.Contains(env.content, "\n"+envJoinToken+"="+p.Token+"\n") ||
		!strings.HasPrefix(env.content, envManager+"="+p.Manager+"\n") {
		t.Errorf("env file lacks the manager or token:\n%s", env.content)
	}
	script, ok := files[startScriptPath]
	if !ok || script.perm != "0700" {
		t.Fatalf("start script missing or not 0700: %+v", files)
	}
	if strings.Contains(script.content, "wtj_") {
		t.Error("the join token is in the start script")
	}
	for _, want := range []string{"--env-file \"$env_file\"", "apt-get install -y -q docker.io", "https://get.docker.com",
		"image=" + shellQuote(p.Image) + "\n", "--restart unless-stopped", "/var/run/docker.sock:/var/run/docker.sock",
		"webtopui-agent:/data"} {
		if !strings.Contains(script.content, want) {
			t.Errorf("start script lacks %q", want)
		}
	}
	// Extra variables that cannot go into an env file are left out.
	bad := UserData(BootPayload{Manager: "m\nX=1", Token: "t", Env: map[string]string{"A": "x\nY=2", "B C": "1", envManager: "z"}})
	got := parseUserData(t, bad)[agentEnvFile].content
	if got != envManager+"=mX=1\n"+envJoinToken+"=t\n" {
		t.Errorf("invalid entries reached the env file:\n%s", got)
	}
	if def := parseUserData(t, UserData(BootPayload{Manager: "m", Token: "t"}))[startScriptPath].content; !strings.Contains(def, "image='"+DefaultAgentImage+"'") {
		t.Error("no default image")
	}
}

const fakeDocker = `#!/bin/sh
case "$1" in
info) exit 0 ;;
container) [ -f "$FAKE_DIR/exists" ] ;;
run)
	shift
	printf '%s\n' "$@" >"$FAKE_DIR/run.args"
	: >"$FAKE_DIR/exists"
	;;
*) exit 2 ;;
esac
`

type shellEnv struct {
	name  string
	shell []string // command that runs a script file
	path  string   // PATH for the script
}

// shells returns dash/sh with the system tools and, when available,
// busybox sh with busybox tools only.
func shells(t *testing.T) []shellEnv {
	needShell(t)
	envs := []shellEnv{{name: "sh", shell: []string{"sh"}, path: os.Getenv("PATH")}}
	if bb, err := exec.LookPath("busybox"); err == nil {
		dir := t.TempDir()
		for _, tool := range []string{"sh", "sed", "grep", "base64", "tr", "rm", "chmod", "mv", "printf", "echo", "sleep", "cat"} {
			if err := os.Symlink(bb, filepath.Join(dir, tool)); err != nil {
				t.Fatal(err)
			}
		}
		envs = append(envs, shellEnv{name: "busybox", shell: []string{bb, "sh"}, path: dir})
	}
	return envs
}

// runScript runs script with a fake docker and returns the docker run
// arguments ("" when docker run was not called) and the error.
func runScript(t *testing.T, se shellEnv, dir, script string, env ...string) (string, error) {
	t.Helper()
	docker := filepath.Join(dir, "docker")
	if err := os.WriteFile(docker, []byte(fakeDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "script.sh")
	if err := os.WriteFile(file, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "run.args"))
	cmd := exec.Command(se.shell[0], append(se.shell[1:], file)...)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + se.path, "FAKE_DIR=" + dir, "WEBTOPUI_DOCKER=" + docker,
		"WEBTOPUI_AGENT_ENV_FILE=" + filepath.Join(dir, "agent.env")}, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Logf("%s output:\n%s", se.name, out)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "run.args"))
	return string(args), err
}

func wantRunArgs(envFile, image string) string {
	return strings.Join([]string{"-d", "--name", "webtopui-agent", "--restart", "unless-stopped",
		"-v", "/var/run/docker.sock:/var/run/docker.sock", "-v", "webtopui-agent:/data",
		"--env-file", envFile, image, "webtopui-agent"}, "\n") + "\n"
}

func TestBootScriptRuns(t *testing.T) {
	script, unit := BootScript()
	if !strings.HasPrefix(script, "#!/bin/sh\n") || strings.Contains(script, "jq") {
		t.Fatal("not a plain sh script")
	}
	for _, want := range []string{"After=network-online.target docker.service", "Type=oneshot",
		"ExecStart=" + BootScriptPath, "WantedBy=multi-user.target"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q", want)
		}
	}
	for _, se := range shells(t) {
		t.Run(se.name, func(t *testing.T) {
			cases := []struct {
				name  string
				p     BootPayload
				image string
			}{
				{"hostile", hostilePayload(), hostilePayload().Image},
				{"minimal", BootPayload{Manager: "https://m.example.com", Token: "tok"}, DefaultAgentImage},
				{"env without image", BootPayload{Manager: "m", Token: "t", Env: map[string]string{"A": "1", "B": `"`}}, DefaultAgentImage},
			}
			for _, tc := range cases {
				dir := t.TempDir()
				serial := filepath.Join(dir, "product_serial")
				if err := os.WriteFile(serial, []byte(tc.p.Encode()+"\n"), 0o400); err != nil {
					t.Fatal(err)
				}
				envPath := filepath.Join(dir, "agent.env")
				args, err := runScript(t, se, dir, script, "WEBTOPUI_BOOT_SERIAL="+serial)
				if err != nil {
					t.Fatalf("%s: %v", tc.name, err)
				}
				if args != wantRunArgs(envPath, tc.image) {
					t.Errorf("%s: docker run args:\n%s", tc.name, args)
				}
				got, err := os.ReadFile(envPath)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != envFile(tc.p) {
					t.Errorf("%s: env file\n got %q\nwant %q", tc.name, got, envFile(tc.p))
				}
				if st, _ := os.Stat(envPath); st.Mode().Perm() != 0o600 {
					t.Errorf("%s: env file mode %v", tc.name, st.Mode().Perm())
				}
				// Idempotent: the container exists now.
				_ = os.WriteFile(serial, []byte("garbage"), 0o600)
				if args, err := runScript(t, se, dir, script, "WEBTOPUI_BOOT_SERIAL="+serial); err != nil || args != "" {
					t.Errorf("%s: second run: err %v, docker run %q", tc.name, err, args)
				}
			}

			// Refusals: no payload, a broken one, a hostile image.
			for name, content := range map[string]string{
				"empty":     "",
				"not set":   "Not Specified",
				"no token":  base64.StdEncoding.EncodeToString([]byte(`{"m":"x"}`)),
				"bad image": BootPayload{Manager: "m", Token: "t", Image: "$(touch PWNED)"}.Encode(),
				"option":    BootPayload{Manager: "m", Token: "t", Image: "--privileged"}.Encode(),
			} {
				dir := t.TempDir()
				serial := filepath.Join(dir, "product_serial")
				_ = os.WriteFile(serial, []byte(content), 0o600)
				args, err := runScript(t, se, dir, script, "WEBTOPUI_BOOT_SERIAL="+serial)
				if err == nil || args != "" {
					t.Errorf("%s: err %v, docker run %q", name, err, args)
				}
				if _, err := os.Stat(filepath.Join(dir, "PWNED")); err == nil {
					t.Errorf("%s: command substitution ran", name)
				}
			}
		})
	}
}

func TestUserDataScriptRuns(t *testing.T) {
	for _, se := range shells(t) {
		t.Run(se.name, func(t *testing.T) {
			for _, tc := range []struct {
				image string
				ok    bool
			}{
				{"registry.example.com:5000/org/webtopui@sha256:0123abcd", true},
				{"", true},
				{"$(touch PWNED)", false},
				{"x'; touch PWNED; '", false},
				{"-v/:/host", false},
			} {
				dir := t.TempDir()
				p := BootPayload{Manager: "https://m", Token: "secret-token", Image: tc.image}
				files := parseUserData(t, UserData(p))
				envPath := filepath.Join(dir, "agent.env")
				if err := os.WriteFile(envPath, []byte(files[agentEnvFile].content), 0o600); err != nil {
					t.Fatal(err)
				}
				args, err := runScript(t, se, dir, files[startScriptPath].content)
				if _, serr := os.Stat(filepath.Join(dir, "PWNED")); serr == nil {
					t.Fatalf("%q: command substitution ran", tc.image)
				}
				if !tc.ok {
					if err == nil || args != "" {
						t.Errorf("%q: accepted (err %v, args %q)", tc.image, err, args)
					}
					continue
				}
				want := tc.image
				if want == "" {
					want = DefaultAgentImage
				}
				if err != nil || args != wantRunArgs(envPath, want) {
					t.Errorf("%q: err %v, docker run args:\n%s", tc.image, err, args)
				}
				if strings.Contains(args, "secret-token") {
					t.Error("the token is on the docker command line")
				}
			}
		})
	}
}

func TestTemplateInstallScript(t *testing.T) {
	script, unit := BootScript()
	if strings.Contains(script, templateDelim) || strings.Contains(unit, templateDelim) {
		t.Fatal("the here-document delimiter occurs in the payload")
	}
	s := TemplateInstallScript()
	for _, want := range []string{"#!/bin/sh\n", "<<'" + templateDelim + "'\n" + script + templateDelim + "\n",
		"<<'" + templateDelim + "'\n" + unit + templateDelim + "\n", "chmod 0755 " + BootScriptPath,
		"systemctl enable " + BootUnitName} {
		if !strings.Contains(s, want) {
			t.Errorf("install script lacks %q", want)
		}
	}
	for _, se := range shells(t) {
		args := append(append([]string(nil), se.shell[1:]...), "-n")
		cmd := exec.Command(se.shell[0], args...)
		cmd.Stdin = strings.NewReader(s)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s -n: %v: %s", se.name, err, out)
		}
	}
}
