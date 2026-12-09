// Package storage implements storage providers: cloud drives and object
// stores that rclone mounts into sessions (PLAN §4.6).
//
// An admin defines a provider (a kind plus provider-level settings such as
// OAuth client credentials or an S3 endpoint). A storage mapping adds the
// per-user settings (bucket and path, WebDAV account, or an OAuth token from
// the "Connect" flow), a target path in the desktop and a read-only flag. At
// launch, an rclone sidecar container on the session's Docker host mounts the
// remote on a host directory with shared propagation, and the session
// container bind-mounts that directory with slave propagation, so the desktop
// needs no FUSE privileges. Secrets reach the sidecar only in its rclone.conf.
//
// This package is pure: it describes kinds, validates settings, renders
// rclone.conf, runs the OAuth code exchange and builds the sidecar's
// container spec. Creating containers is the caller's job.
package storage

import (
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Field types.
const (
	FieldString   = "string"
	FieldPassword = "password"
	FieldSelect   = "select"
	FieldBool     = "bool"
	FieldTextarea = "textarea"
)

// Field is one setting of a provider or mapping, as shown in the admin UI.
// Secret fields travel in the secrets map (never in cfg) and are not
// returned by the API once stored.
type Field struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Help     string   `json:"help,omitempty"`
	Type     string   `json:"type"`
	Required bool     `json:"required"`
	Secret   bool     `json:"secret"`
	Default  string   `json:"default,omitempty"`
	Options  []string `json:"options,omitempty"`
}

// OAuthSpec describes a kind's authorization-code flow.
type OAuthSpec struct {
	AuthURL    string            `json:"auth_url"`
	TokenURL   string            `json:"token_url"`
	Scopes     []string          `json:"scopes"`
	AuthParams map[string]string `json:"auth_params,omitempty"`
	// PKCE: the provider accepts an S256 code challenge.
	PKCE bool `json:"pkce"`
}

// Kind is a storage provider type.
type Kind struct {
	Kind        string `json:"kind"`
	Label       string `json:"label"`
	Description string `json:"description"`
	RcloneType  string `json:"rclone_type"`
	// OAuth is nil for kinds configured with credentials.
	OAuth *OAuthSpec `json:"oauth,omitempty"`
	// ProviderFields are set by the admin on the provider.
	ProviderFields []Field `json:"provider_fields"`
	// MappingFields are set on each mapping.
	MappingFields []Field `json:"mapping_fields"`
}

// maxValueLen bounds a single setting.
const maxValueLen = 4096

var pathField = Field{Key: "path", Label: "Folder", Type: FieldString,
	Help: "Folder inside the remote to mount (empty = its root). Templates such as {username} are allowed."}

func clientFields(console string) []Field {
	return []Field{
		{Key: "client_id", Label: "OAuth client ID", Type: FieldString, Required: true,
			Help: "From " + console + ". Register webtopUI's redirect URI (shown on this page) with the client."},
		{Key: "client_secret", Label: "OAuth client secret", Type: FieldPassword, Required: true, Secret: true},
	}
}

// Kinds is the catalog of provider kinds.
var Kinds = []Kind{
	{
		Kind: "s3", Label: "S3", RcloneType: "s3",
		Description: "Amazon S3 or an S3-compatible store (MinIO, Ceph, Wasabi, …).",
		ProviderFields: []Field{
			{Key: "provider", Label: "S3 provider", Type: FieldSelect, Required: true, Default: "AWS",
				Options: []string{"AWS", "Minio", "Ceph", "Wasabi", "Other"}},
			{Key: "endpoint", Label: "Endpoint", Type: FieldString,
				Help: "https://s3.example.com (empty = AWS)."},
			{Key: "region", Label: "Region", Type: FieldString, Help: "For example us-east-1."},
			{Key: "force_path_style", Label: "Path-style addressing", Type: FieldBool,
				Help: "Address buckets as <endpoint>/<bucket> (most self-hosted stores). Empty = rclone's default for the provider."},
			{Key: "access_key_id", Label: "Access key ID", Type: FieldPassword, Secret: true,
				Help: "Shared credentials for every mapping of this provider (optional; mappings may bring their own)."},
			{Key: "secret_access_key", Label: "Secret access key", Type: FieldPassword, Secret: true},
		},
		MappingFields: []Field{
			{Key: "bucket", Label: "Bucket", Type: FieldString, Required: true},
			pathField,
			{Key: "access_key_id", Label: "Access key ID", Type: FieldPassword, Secret: true,
				Help: "Overrides the provider's credentials."},
			{Key: "secret_access_key", Label: "Secret access key", Type: FieldPassword, Secret: true},
		},
	},
	{
		Kind: "webdav", Label: "WebDAV", RcloneType: "webdav",
		Description: "A WebDAV server (Nextcloud, ownCloud, SharePoint, or any other).",
		ProviderFields: []Field{
			{Key: "vendor", Label: "Server type", Type: FieldSelect, Required: true, Default: "other",
				Options: []string{"other", "nextcloud", "owncloud", "sharepoint"}},
			{Key: "url", Label: "Default URL", Type: FieldString,
				Help: "Used by mappings that leave the URL empty."},
		},
		MappingFields: []Field{
			{Key: "url", Label: "URL", Type: FieldString, Help: "WebDAV URL (empty = the provider's default)."},
			{Key: "user", Label: "User name", Type: FieldString},
			{Key: "pass", Label: "Password", Type: FieldPassword, Secret: true},
			pathField,
		},
	},
	{
		Kind: "nextcloud", Label: "Nextcloud", RcloneType: "webdav",
		Description: "A Nextcloud server over WebDAV, with an app password.",
		ProviderFields: []Field{
			{Key: "url", Label: "Default server URL", Type: FieldString,
				Help: "https://cloud.example.com, used by mappings that leave the URL empty."},
		},
		MappingFields: []Field{
			{Key: "url", Label: "Server URL", Type: FieldString,
				Help: "https://cloud.example.com (empty = the provider's default). A URL without /remote.php/ becomes <url>/remote.php/dav/files/<user>/."},
			{Key: "user", Label: "User name", Type: FieldString, Required: true},
			{Key: "pass", Label: "App password", Type: FieldPassword, Required: true, Secret: true,
				Help: "Create one under Personal settings → Security → Devices & sessions."},
			pathField,
		},
	},
	{
		Kind: "gdrive", Label: "Google Drive", RcloneType: "drive",
		Description: "Google Drive, connected by each user with their Google account.",
		OAuth: &OAuthSpec{
			AuthURL: "https://accounts.google.com/o/oauth2/auth", TokenURL: "https://oauth2.googleapis.com/token",
			Scopes:     []string{"https://www.googleapis.com/auth/drive"},
			AuthParams: map[string]string{"access_type": "offline", "prompt": "consent"},
			PKCE:       true,
		},
		ProviderFields: clientFields("the Google Cloud console (OAuth client of type \"Web application\", Drive API enabled)"),
		MappingFields: []Field{
			{Key: "root_folder_id", Label: "Root folder ID", Type: FieldString,
				Help: "Mount this folder instead of My Drive (the ID at the end of the folder's URL)."},
			pathField,
		},
	},
	{
		Kind: "onedrive", Label: "OneDrive", RcloneType: "onedrive",
		Description: "Microsoft OneDrive (personal or business), connected by each user with their Microsoft account.",
		OAuth: &OAuthSpec{
			AuthURL:  "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
			TokenURL: "https://login.microsoftonline.com/common/oauth2/v2.0/token",
			Scopes:   []string{"Files.ReadWrite.All", "offline_access"},
			PKCE:     true,
		},
		ProviderFields: clientFields("the Microsoft Entra admin center (app registration with a \"Web\" redirect URI)"),
		MappingFields: []Field{
			{Key: "drive_id", Label: "Drive ID", Type: FieldString, Help: "Filled in by Connect."},
			{Key: "drive_type", Label: "Drive type", Type: FieldSelect, Help: "Filled in by Connect.",
				Options: []string{"personal", "business", "documentLibrary"}},
			pathField,
		},
	},
	{
		Kind: "dropbox", Label: "Dropbox", RcloneType: "dropbox",
		Description: "Dropbox, connected by each user with their Dropbox account.",
		OAuth: &OAuthSpec{
			AuthURL: "https://www.dropbox.com/oauth2/authorize", TokenURL: "https://api.dropboxapi.com/oauth2/token",
			AuthParams: map[string]string{"token_access_type": "offline"},
			PKCE:       true,
		},
		ProviderFields: clientFields("the Dropbox App Console (scoped app with files.content.read/write)"),
		MappingFields:  []Field{pathField},
	},
}

// LookupKind returns the catalog entry of kind.
func LookupKind(kind string) (*Kind, bool) {
	for i := range Kinds {
		if Kinds[i].Kind == kind {
			return &Kinds[i], true
		}
	}
	return nil, false
}

// ValidateProvider checks a provider's settings. cfg holds the plain fields
// and secrets the secret ones. With keepSecrets (an update), a secret absent
// from secrets keeps its stored value and is not checked; a present empty
// one clears it. The result maps field keys (or "kind") to messages; it is
// empty when the settings are valid.
func ValidateProvider(kind string, cfg, secrets map[string]string, keepSecrets bool) map[string]string {
	k, ok := LookupKind(kind)
	if !ok {
		return map[string]string{"kind": fmt.Sprintf("unknown storage kind %q", kind)}
	}
	errs := validateFields(k.ProviderFields, cfg, secrets, keepSecrets)
	switch kind {
	case "s3":
		checkURL(errs, cfg, "endpoint")
		checkPair(errs, secrets, keepSecrets, "access_key_id", "secret_access_key")
	case "webdav", "nextcloud":
		checkURL(errs, cfg, "url")
	}
	return errs
}

// ValidateMapping checks a mapping's settings (as stored, templates
// unexpanded). Settings that depend on the provider, such as a WebDAV URL
// left to the provider's default, are checked by Config.
func ValidateMapping(kind string, cfg, secrets map[string]string, keepSecrets bool) map[string]string {
	k, ok := LookupKind(kind)
	if !ok {
		return map[string]string{"kind": fmt.Sprintf("unknown storage kind %q", kind)}
	}
	errs := validateFields(k.MappingFields, cfg, secrets, keepSecrets)
	if p := cfg["path"]; p != "" && errs["path"] == "" {
		for _, seg := range strings.Split(p, "/") {
			if seg == ".." || seg == "." {
				errs["path"] = "must not contain . or .. segments"
			}
		}
	}
	switch kind {
	case "s3":
		if b := cfg["bucket"]; b != "" && errs["bucket"] == "" && strings.ContainsAny(b, "/ \\") {
			errs["bucket"] = "must be a bucket name, without / or spaces (use Folder for a path)"
		}
		checkPair(errs, secrets, keepSecrets, "access_key_id", "secret_access_key")
	case "webdav", "nextcloud":
		checkURL(errs, cfg, "url")
	case "gdrive":
		if id := cfg["root_folder_id"]; id != "" && strings.ContainsAny(id, "/ ") {
			errs["root_folder_id"] = "must be a folder ID, not a URL or path"
		}
	}
	return errs
}

func validateFields(fields []Field, cfg, secrets map[string]string, keepSecrets bool) map[string]string {
	errs := map[string]string{}
	byKey := map[string]*Field{}
	for i := range fields {
		byKey[fields[i].Key] = &fields[i]
	}
	for key := range cfg {
		if f, ok := byKey[key]; !ok {
			errs[key] = "unknown field"
		} else if f.Secret {
			errs[key] = "is a secret; send it with the secrets"
		}
	}
	for key := range secrets {
		if f, ok := byKey[key]; !ok {
			errs[key] = "unknown field"
		} else if !f.Secret {
			errs[key] = "is not a secret; send it with the settings"
		}
	}
	for _, f := range fields {
		if errs[f.Key] != "" {
			continue
		}
		src := cfg
		if f.Secret {
			src = secrets
		}
		v, present := src[f.Key]
		if f.Secret && keepSecrets && !present {
			continue
		}
		if v == "" {
			if f.Required {
				errs[f.Key] = "is required"
			}
			continue
		}
		if msg := checkValue(f, v); msg != "" {
			errs[f.Key] = msg
		}
	}
	return errs
}

func checkValue(f Field, v string) string {
	if len(v) > maxValueLen {
		return fmt.Sprintf("must be at most %d bytes", maxValueLen)
	}
	if !utf8.ValidString(v) {
		return "must be valid UTF-8"
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			if f.Type == FieldTextarea && (r == '\n' || r == '\t') {
				continue
			}
			return "must not contain control characters or line breaks"
		}
	}
	switch f.Type {
	case FieldSelect:
		for _, o := range f.Options {
			if v == o {
				return ""
			}
		}
		return "must be one of " + strings.Join(f.Options, ", ")
	case FieldBool:
		if v != "true" && v != "false" {
			return "must be true or false"
		}
	}
	if f.Type != FieldPassword && strings.TrimSpace(v) != v {
		return "must not start or end with spaces"
	}
	return ""
}

func checkURL(errs map[string]string, cfg map[string]string, key string) {
	v := cfg[key]
	if v == "" || errs[key] != "" {
		return
	}
	if strings.Contains(v, "{") { // a template; checked once expanded
		return
	}
	if err := checkHTTPURL(v); err != nil {
		errs[key] = err.Error()
	}
}

func checkHTTPURL(v string) error {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("must be an http:// or https:// URL")
	}
	if u.User != nil {
		return fmt.Errorf("must not contain credentials")
	}
	return nil
}

// checkPair requires both of two secrets or neither.
func checkPair(errs map[string]string, secrets map[string]string, keepSecrets bool, a, b string) {
	va, pa := secrets[a]
	vb, pb := secrets[b]
	if keepSecrets && (!pa || !pb) {
		return // the stored half is unknown here
	}
	if va != "" && vb == "" && errs[b] == "" {
		errs[b] = "is required with " + a
	}
	if vb != "" && va == "" && errs[a] == "" {
		errs[a] = "is required with " + b
	}
}
