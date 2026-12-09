package storage

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"
)

// RemoteName is the name of the only remote in a rendered rclone.conf.
const RemoteName = "remote"

// obscureKey is rclone's fixed, public key for obscuring passwords in its
// config (fs/config/obscure). Obscuring is not encryption: it only keeps
// passwords from being read at a glance.
var obscureKey = []byte{
	0x9c, 0x93, 0x5b, 0x48, 0x73, 0x0a, 0x55, 0x4d,
	0x6b, 0xfd, 0x7c, 0x63, 0xc8, 0x86, 0xa9, 0x2b,
	0xd3, 0x90, 0x19, 0x8e, 0xb8, 0x12, 0x8a, 0xfb,
	0xf4, 0xde, 0x16, 0x2b, 0x8b, 0x95, 0xf6, 0x38,
}

// Obscure obscures a password the way `rclone obscure` does: AES-256-CTR
// with rclone's key and a random IV, IV||ciphertext encoded as unpadded
// URL-safe base64.
func Obscure(plain string) (string, error) {
	buf := make([]byte, aes.BlockSize+len(plain))
	if _, err := rand.Read(buf[:aes.BlockSize]); err != nil {
		return "", err
	}
	if err := obscureXOR(buf[aes.BlockSize:], []byte(plain), buf[:aes.BlockSize]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// Reveal undoes Obscure (and `rclone obscure`).
func Reveal(obscured string) (string, error) {
	buf, err := base64.RawURLEncoding.DecodeString(obscured)
	if err != nil {
		return "", fmt.Errorf("reveal: not an obscured password: %w", err)
	}
	if len(buf) < aes.BlockSize {
		return "", errors.New("reveal: not an obscured password: too short")
	}
	out := make([]byte, len(buf)-aes.BlockSize)
	if err := obscureXOR(out, buf[aes.BlockSize:], buf[:aes.BlockSize]); err != nil {
		return "", err
	}
	return string(out), nil
}

func obscureXOR(dst, src, iv []byte) error {
	block, err := aes.NewCipher(obscureKey)
	if err != nil {
		return err
	}
	cipher.NewCTR(block, iv).XORKeyStream(dst, src)
	return nil
}

// conf builds an rclone.conf section.
//
// rclone v1.76.0 reads its config with a fork of goconfig, which was
// checked with `rclone config dump`: each line is trimmed; a line starting
// with # or ; is a comment (# or ; later in a value is literal); the key
// ends at the first = or :; the value is the rest of the line, trimmed. A
// value starting with a backtick is unquoted up to the last backtick on the
// line, and one starting with """ up to the last """. Double and single
// quotes are otherwise literal, and there are no escape sequences or
// variable expansion. So a value is written as is unless it has leading or
// trailing white space or starts with a backtick or """; then it is wrapped
// in backticks, which always round-trips because the closing backtick is
// the last one on the line. Line breaks and other control characters
// cannot be represented and are rejected.
type conf struct {
	b   strings.Builder
	err error
}

func newConf(rcloneType string) *conf {
	c := &conf{}
	c.b.WriteString("[" + RemoteName + "]\n")
	c.set("type", rcloneType)
	return c
}

// set writes key = value; an empty value is left out.
func (c *conf) set(key, value string) {
	if value == "" || c.err != nil {
		return
	}
	if err := confValueOK(value); err != nil {
		c.err = fmt.Errorf("%s %w", key, err)
		return
	}
	c.b.WriteString(key + " = " + quoteConfValue(value) + "\n")
}

func (c *conf) setSecret(key, plain string) {
	if plain == "" || c.err != nil {
		return
	}
	o, err := Obscure(plain)
	if err != nil {
		c.err = err
		return
	}
	c.set(key, o)
}

func (c *conf) result() (string, error) {
	if c.err != nil {
		return "", c.err
	}
	return c.b.String(), nil
}

func confValueOK(v string) error {
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return errors.New("must not contain line breaks or control characters")
		}
	}
	return nil
}

func quoteConfValue(v string) string {
	if strings.TrimSpace(v) != v || v[0] == '`' || strings.HasPrefix(v, `"""`) {
		return "`" + v + "`"
	}
	return v
}

// unquoteConfValue reads a value the way rclone does (see conf).
func unquoteConfValue(v string) string {
	v = strings.TrimSpace(v)
	for _, q := range []string{"`", `"""`} {
		if len(v) >= 2 && strings.HasPrefix(v, q) {
			if i := strings.LastIndex(v[len(q):], q); i >= 0 {
				return v[len(q) : len(q)+i]
			}
			return v
		}
	}
	return v
}

// Config renders an rclone.conf with one remote, named "remote", for a
// mapping. provider and mapping hold plain settings (mapping templates
// already expanded), providerSecrets and mappingSecrets the secret ones in
// clear text (passwords are obscured here). token is the OAuth token JSON
// in rclone's format for OAuth kinds (see Exchange).
func Config(kind string, provider, providerSecrets, mapping, mappingSecrets map[string]string, token string) (string, error) {
	k, ok := LookupKind(kind)
	if !ok {
		return "", fmt.Errorf("unknown storage kind %q", kind)
	}
	c := newConf(k.RcloneType)
	switch kind {
	case "s3":
		if mapping["bucket"] == "" {
			return "", errors.New("bucket is required")
		}
		p := provider["provider"]
		if p == "" {
			p = "Other"
			if provider["endpoint"] == "" {
				p = "AWS"
			}
		}
		c.set("provider", p)
		c.set("env_auth", "false")
		keys := providerSecrets
		if mappingSecrets["access_key_id"] != "" {
			keys = mappingSecrets
		}
		c.set("access_key_id", keys["access_key_id"])
		c.set("secret_access_key", keys["secret_access_key"])
		c.set("region", provider["region"])
		if ep := provider["endpoint"]; ep != "" {
			if err := checkHTTPURL(ep); err != nil {
				return "", fmt.Errorf("endpoint %w", err)
			}
			c.set("endpoint", ep)
		}
		c.set("force_path_style", provider["force_path_style"])
		// Mappings often share a bucket that the keys may not create.
		c.set("no_check_bucket", "true")
	case "webdav", "nextcloud":
		u := mapping["url"]
		if u == "" {
			u = provider["url"]
		}
		if u == "" {
			return "", errors.New("url is required (on the mapping or as the provider's default)")
		}
		if err := checkHTTPURL(u); err != nil {
			return "", fmt.Errorf("url %w", err)
		}
		vendor := provider["vendor"]
		if kind == "nextcloud" {
			vendor = "nextcloud"
			if mapping["user"] == "" {
				return "", errors.New("user is required")
			}
			u = NextcloudURL(u, mapping["user"])
		}
		if vendor == "" {
			vendor = "other"
		}
		c.set("url", u)
		c.set("vendor", vendor)
		c.set("user", mapping["user"])
		c.setSecret("pass", mappingSecrets["pass"])
	case "gdrive", "onedrive", "dropbox":
		if provider["client_id"] == "" || providerSecrets["client_secret"] == "" {
			return "", errors.New("the provider's OAuth client is not configured")
		}
		tok, err := normalizeToken(token)
		if err != nil {
			return "", err
		}
		c.set("client_id", provider["client_id"])
		c.set("client_secret", providerSecrets["client_secret"])
		switch kind {
		case "gdrive":
			c.set("scope", "drive")
			c.set("root_folder_id", mapping["root_folder_id"])
		case "onedrive":
			if mapping["drive_id"] == "" || mapping["drive_type"] == "" {
				return "", errors.New("drive_id and drive_type are missing; connect the account again")
			}
			c.set("drive_id", mapping["drive_id"])
			c.set("drive_type", mapping["drive_type"])
		}
		c.set("token", tok)
	default:
		return "", fmt.Errorf("storage kind %q has no rclone config", kind)
	}
	return c.result()
}

// NextcloudURL turns a Nextcloud server URL into the user's WebDAV files
// URL (<server>/remote.php/dav/files/<user>/). A URL that already points
// into /remote.php/ is returned unchanged.
func NextcloudURL(server, user string) string {
	if strings.Contains(server, "/remote.php/") {
		return server
	}
	return strings.TrimRight(server, "/") + "/remote.php/dav/files/" + url.PathEscape(user) + "/"
}

// RemotePath is the rclone path a mapping mounts: "remote:" followed by
// the bucket and folder for S3, or the folder for the other kinds (a
// Google Drive root folder is set in the config). The folder is cleaned
// and cannot climb above the remote's root.
func RemotePath(kind string, mapping map[string]string) string {
	p := cleanRemotePath(mapping["path"])
	if kind == "s3" {
		b := strings.Trim(mapping["bucket"], "/")
		if p == "" {
			p = b
		} else {
			p = b + "/" + p
		}
	}
	return RemoteName + ":" + p
}

func cleanRemotePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return strings.TrimPrefix(path.Clean("/"+p), "/")
}

// rcloneToken is the token JSON rclone stores in its config (an
// oauth2.Token as encoding/json writes it).
type rcloneToken struct {
	AccessToken  string    `json:"access_token"`
	TokenType    string    `json:"token_type,omitempty"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	Expiry       time.Time `json:"expiry,omitzero"`
}

func normalizeToken(token string) (string, error) {
	if strings.TrimSpace(token) == "" {
		return "", errors.New("the account is not connected (no OAuth token)")
	}
	var t rcloneToken
	if err := json.Unmarshal([]byte(token), &t); err != nil {
		return "", fmt.Errorf("invalid OAuth token: %w", err)
	}
	if t.AccessToken == "" && t.RefreshToken == "" {
		return "", errors.New("invalid OAuth token: no access or refresh token")
	}
	var b bytes.Buffer
	if err := json.Compact(&b, []byte(token)); err != nil {
		return "", fmt.Errorf("invalid OAuth token: %w", err)
	}
	return b.String(), nil
}

// TokenFromConfig returns the token of the remote in an rclone.conf ("" when
// there is none). rclone writes refreshed tokens back to its config, so the
// caller can read the sidecar's config before removing it and store the
// newest token.
func TokenFromConfig(conf string) string {
	section := ""
	for _, line := range strings.Split(conf, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' && line[len(line)-1] == ']' {
			section = line[1 : len(line)-1]
			continue
		}
		i := strings.IndexAny(line, "=:")
		if section != RemoteName || i <= 0 || strings.TrimSpace(line[:i]) != "token" {
			continue
		}
		return unquoteConfValue(line[i+1:])
	}
	return ""
}
