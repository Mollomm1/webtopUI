package autoscale

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultAgentImage runs the agent when a boot payload names no image.
	DefaultAgentImage = "webtopui:latest"
	// BootScriptPath is where a Proxmox template installs BootScript.
	BootScriptPath = "/usr/local/sbin/webtopui-agent-boot"
	// BootUnitName is the systemd unit (the unit text of BootScript) that
	// runs it at boot.
	BootUnitName = "webtopui-agent-boot.service"

	agentEnvFile    = "/etc/webtopui-agent.env"
	startScriptPath = "/usr/local/sbin/webtopui-agent-start"
	envManager      = "WEBTOPUI_AGENT_MANAGER"
	envJoinToken    = "WEBTOPUI_AGENT_JOIN_TOKEN"
)

// BootPayload is what a new host needs to join: the manager's agent endpoint
// and a join token, plus the agent image and extra agent environment.
type BootPayload struct {
	Manager string            `json:"m"`
	Token   string            `json:"t"`
	Image   string            `json:"i,omitempty"`
	Env     map[string]string `json:"e,omitempty"`
}

// Encode returns the payload as compact JSON in standard base64 (no
// newlines). BootScript parses exactly this form.
func (p BootPayload) Encode() string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(p) // strings and a string map always encode
	return base64.StdEncoding.EncodeToString(bytes.TrimRight(buf.Bytes(), "\n"))
}

// DecodeBootPayload parses what Encode returned (white space is ignored).
func DecodeBootPayload(s string) (BootPayload, error) {
	var p BootPayload
	s = strings.Join(strings.Fields(s), "")
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		if b, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "=")); err != nil {
			return p, fmt.Errorf("autoscale: boot payload: not base64: %w", err)
		}
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return BootPayload{}, fmt.Errorf("autoscale: boot payload: %w", err)
	}
	if p.Manager == "" || p.Token == "" {
		return BootPayload{}, errors.New("autoscale: boot payload: no manager endpoint or join token")
	}
	return p, nil
}

var (
	envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	imageRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,254}$`)
)

// Validate checks that the payload can go into the agent's env file and be
// parsed by BootScript: no white space or control characters in the
// manager endpoint and token, an image reference of [A-Za-z0-9._/:@-], and
// extra variables with valid names (not the two webtopUI sets) and
// single-line values. UserData and BootScript leave out what fails.
func (p BootPayload) Validate() error {
	if p.Manager == "" || !wordOK(p.Manager) {
		return errors.New("autoscale: boot payload: the manager endpoint must be set, without spaces or control characters")
	}
	if p.Token == "" || !wordOK(p.Token) {
		return errors.New("autoscale: boot payload: the join token must be set, without spaces or control characters")
	}
	if p.Image != "" && !imageRe.MatchString(p.Image) {
		return fmt.Errorf("autoscale: boot payload: invalid image %q", p.Image)
	}
	for _, k := range sortedKeys(p.Env) {
		if !envNameRe.MatchString(k) || k == envManager || k == envJoinToken {
			return fmt.Errorf("autoscale: boot payload: invalid environment variable name %q", k)
		}
		if !envValueOK(p.Env[k]) {
			return fmt.Errorf("autoscale: boot payload: the value of %s must be one line of text", k)
		}
	}
	return nil
}

func wordOK(s string) bool {
	return envValueOK(s) && !strings.ContainsAny(s, " \t")
}

// envValueOK accepts one line of UTF-8 text that encoding/json writes
// without \u escapes (BootScript only undoes \" and \\).
func envValueOK(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == ' ' || r == ' ' {
			return false
		}
	}
	return true
}

// envFile renders the agent's env file (docker --env-file format: one
// KEY=value per line, taken literally).
func envFile(p BootPayload) string {
	var b strings.Builder
	b.WriteString(envManager + "=" + stripControl(p.Manager) + "\n")
	b.WriteString(envJoinToken + "=" + stripControl(p.Token) + "\n")
	for _, k := range sortedKeys(p.Env) {
		if envNameRe.MatchString(k) && k != envManager && k != envJoinToken && envValueOK(p.Env[k]) {
			b.WriteString(k + "=" + p.Env[k] + "\n")
		}
	}
	return b.String()
}

func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == ' ' || r == ' ' {
			return -1
		}
		return r
	}, s)
}

// shellQuote quotes s as one POSIX shell word (NUL bytes, which no shell
// word can hold, are dropped).
func shellQuote(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// UserData renders cloud-init user data (#cloud-config) for a new host. It
// writes the agent's environment (manager endpoint, join token, extra
// variables) to /etc/webtopui-agent.env with mode 0600, and a start script
// that installs Docker when missing (docker.io with apt, else the
// get.docker.com script), then runs the agent container with --env-file:
// the join token never appears on a command line. Both files are base64 in
// the YAML, so no value can break out of it.
func UserData(p BootPayload) string {
	image := p.Image
	if image == "" {
		image = DefaultAgentImage
	}
	var b strings.Builder
	b.WriteString("#cloud-config\n")
	b.WriteString("# webtopUI: installs Docker when missing and starts the webtopUI agent.\n")
	b.WriteString("write_files:\n")
	writeFile(&b, agentEnvFile, "0600", envFile(p))
	writeFile(&b, startScriptPath, "0700", startScript(image))
	b.WriteString("runcmd:\n")
	b.WriteString("  - [sh, " + startScriptPath + "]\n")
	return b.String()
}

func writeFile(b *strings.Builder, path, mode, content string) {
	b.WriteString("  - path: " + path + "\n")
	b.WriteString("    owner: root:root\n")
	b.WriteString("    permissions: '" + mode + "'\n")
	b.WriteString("    encoding: b64\n")
	b.WriteString("    content: " + base64.StdEncoding.EncodeToString([]byte(content)) + "\n")
}

// The scripts take overrides from the environment for tests only:
// WEBTOPUI_AGENT_ENV_FILE, WEBTOPUI_DOCKER and WEBTOPUI_BOOT_SERIAL.
const shPrelude = `set -eu
env_file=${WEBTOPUI_AGENT_ENV_FILE:-` + agentEnvFile + `}
docker=${WEBTOPUI_DOCKER:-docker}
name=webtopui-agent
log() { echo "webtopui-agent: $*" >&2; }
`

// shWaitDocker waits for the Docker daemon, then stops when the agent
// container exists (this is what makes the scripts idempotent).
const shWaitDocker = `i=0
until $docker info >/dev/null 2>&1; do
	i=$((i + 1))
	if [ "$i" -ge 90 ]; then
		log "Docker is not running"
		exit 1
	fi
	sleep 2
done
if $docker container inspect "$name" >/dev/null 2>&1; then
	log "the $name container exists already"
	exit 0
fi
`

// shRun starts the agent container from $image with $env_file.
const shRun = `case $image in
'' | -* | *[!A-Za-z0-9._/:@-]*)
	log "invalid agent image: $image"
	exit 1
	;;
esac
$docker run -d --name "$name" --restart unless-stopped \
	-v /var/run/docker.sock:/var/run/docker.sock \
	-v webtopui-agent:/data \
	--env-file "$env_file" \
	"$image" webtopui-agent >/dev/null
log "started the $name container ($image)"
`

const shInstallDocker = `if ! command -v "$docker" >/dev/null 2>&1; then
	log "installing Docker"
	if command -v apt-get >/dev/null 2>&1; then
		export DEBIAN_FRONTEND=noninteractive
		apt-get update -q || true
		apt-get install -y -q docker.io || true
	fi
	if ! command -v "$docker" >/dev/null 2>&1; then
		script=$(mktemp)
		if command -v curl >/dev/null 2>&1; then
			curl -fsSL https://get.docker.com -o "$script"
		else
			wget -qO "$script" https://get.docker.com
		fi
		sh "$script"
		rm -f "$script"
	fi
fi
if command -v systemctl >/dev/null 2>&1; then
	systemctl enable --now docker >/dev/null 2>&1 || true
fi
`

// startScript is the script UserData installs; cloud-init has written the
// env file already.
func startScript(image string) string {
	return "#!/bin/sh\n" +
		"# Written by webtopUI cloud-init user data: installs Docker when missing\n" +
		"# and starts the webtopUI agent with the environment in " + agentEnvFile + ".\n" +
		shPrelude +
		"image=" + shellQuote(image) + "\n" +
		shInstallDocker + shWaitDocker + shRun
}

// shReadSerial reads the payload from the SMBIOS serial number and writes
// the env file. It parses the JSON of BootPayload.Encode with sed: the
// members come in the order m, t, i, e, strings escape only " and \ (other
// escapes are refused by Validate), and environment names match
// [A-Za-z_][A-Za-z0-9_]*.
const shReadSerial = `raw=$(tr -d ' \t\r\n' <"$serial_file" 2>/dev/null) || raw=
if [ -z "$raw" ]; then
	log "no boot payload in $serial_file"
	exit 1
fi
json=$(printf '%s' "$raw" | base64 -d 2>/dev/null) || json=
unescape() {
	sed -E 's/\\(["\\/])/\1/g'
}
field() {
	printf '%s\n' "$json" | sed -n -E "$1" | unescape
}
manager=$(field 's/^\{"m":"(([^"\\]|\\.)*)".*$/\1/p')
token=$(field 's/^\{"m":"([^"\\]|\\.)*","t":"(([^"\\]|\\.)*)".*$/\2/p')
image=$(field 's/^\{"m":"([^"\\]|\\.)*","t":"([^"\\]|\\.)*","i":"(([^"\\]|\\.)*)".*$/\3/p')
if [ -z "$manager" ] || [ -z "$token" ]; then
	log "the boot payload in $serial_file has no manager endpoint or join token"
	exit 1
fi
extra=$(printf '%s\n' "$json" |
	sed -n -E 's/^\{"m":"([^"\\]|\\.)*","t":"([^"\\]|\\.)*"(,"i":"([^"\\]|\\.)*")?,"e":\{(.*)\}\}$/\5/p' |
	sed -E 's/"([A-Za-z_][A-Za-z0-9_]*)":"(([^"\\]|\\.)*)",?/\1=\2\
/g' |
	unescape |
	grep -E '^[A-Za-z_][A-Za-z0-9_]*=' |
	grep -v -E '^WEBTOPUI_AGENT_(MANAGER|JOIN_TOKEN)=') || extra=
tmp=$env_file.tmp
rm -f "$tmp"
(
	umask 077
	{
		printf 'WEBTOPUI_AGENT_MANAGER=%s\n' "$manager"
		printf 'WEBTOPUI_AGENT_JOIN_TOKEN=%s\n' "$token"
		if [ -n "$extra" ]; then
			printf '%s\n' "$extra"
		fi
	} >"$tmp"
)
chmod 600 "$tmp"
mv -f "$tmp" "$env_file"
`

// BootScript returns the boot script for Proxmox templates (install it as
// BootScriptPath, mode 0755) and the systemd unit that runs it once per
// boot after docker.service (install it as
// /etc/systemd/system/<BootUnitName> and enable it). The script reads the
// boot payload from /sys/class/dmi/id/product_serial (base64 JSON, see
// BootPayload.Encode), writes /etc/webtopui-agent.env with mode 0600 and
// starts the agent container; it needs only POSIX sh, base64, tr, sed and
// grep. It does nothing when the agent container exists already. The
// template needs Docker installed and must not contain the container.
func BootScript() (script string, unit string) {
	script = "#!/bin/sh\n" +
		"# webtopUI agent boot script for Proxmox VM templates.\n" +
		"# Reads the boot payload webtopUI puts in the SMBIOS serial number, writes\n" +
		"# " + agentEnvFile + " and starts the agent container, unless it exists.\n" +
		shPrelude +
		"serial_file=${WEBTOPUI_BOOT_SERIAL:-/sys/class/dmi/id/product_serial}\n" +
		shWaitDocker + shReadSerial +
		"if [ -z \"$image\" ]; then\n\timage=" + shellQuote(DefaultAgentImage) + "\nfi\n" +
		shRun
	unit = `[Unit]
Description=Start the webtopUI agent from the boot payload
Wants=network-online.target docker.service
After=network-online.target docker.service

[Service]
Type=oneshot
ExecStart=` + BootScriptPath + `
RemainAfterExit=yes
TimeoutStartSec=15min

[Install]
WantedBy=multi-user.target
`
	return script, unit
}

// templateDelim ends the here-documents of TemplateInstallScript.
const templateDelim = "WEBTOPUI_TEMPLATE_EOF"

// TemplateInstallScript returns a shell script that installs BootScript and
// its unit in a Proxmox VM and enables the unit. Run it as root in the VM
// (Docker installed, no agent container), then convert the VM to a template.
func TemplateInstallScript() string {
	script, unit := BootScript()
	return "#!/bin/sh\n" +
		"# Installs the webtopUI agent boot script in a Proxmox VM. Run it as root,\n" +
		"# then shut the VM down and convert it to a template.\n" +
		"set -eu\n" +
		"if ! command -v docker >/dev/null 2>&1; then\n" +
		"\techo 'Install Docker first.' >&2\n\texit 1\nfi\n" +
		"if docker container inspect webtopui-agent >/dev/null 2>&1; then\n" +
		"\techo 'Remove the webtopui-agent container (and its webtopui-agent volume) first: clones must enroll themselves.' >&2\n" +
		"\texit 1\nfi\n" +
		"mkdir -p " + path.Dir(BootScriptPath) + "\n" +
		"cat >" + BootScriptPath + " <<'" + templateDelim + "'\n" + script + templateDelim + "\n" +
		"chmod 0755 " + BootScriptPath + "\n" +
		"cat >/etc/systemd/system/" + BootUnitName + " <<'" + templateDelim + "'\n" + unit + templateDelim + "\n" +
		"systemctl daemon-reload\n" +
		"systemctl enable " + BootUnitName + "\n" +
		"echo 'Installed " + BootScriptPath + " and enabled " + BootUnitName + ".'\n"
}
