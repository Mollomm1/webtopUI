// Package policy is the settings registry (PLAN §6.4): every policy key with
// its type, default and allowed scopes, plus resolution across
// system → groups → workspace and translation to Selkies container env (§6.5).
package policy

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type Kind string

const (
	Bool Kind = "bool"
	Int  Kind = "int"
	Enum Kind = "enum"
	// Ref holds the id of another object (Def.Ref names its kind), or "" for none.
	Ref Kind = "ref"
)

// Kinds of objects a Ref setting points to.
const (
	RefWebFilter     = "web_filter"
	RefEgressGateway = "egress_gateway"
	RefZone          = "zone"
)

type Scope string

const (
	ScopeSystem    Scope = "system"
	ScopeGroup     Scope = "group"
	ScopeWorkspace Scope = "workspace"
)

// Def declares one policy key.
type Def struct {
	Key         string   `json:"key"`
	Type        Kind     `json:"type"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Category    string   `json:"category"`
	Unit        string   `json:"unit,omitempty"`
	Default     any      `json:"default"`
	Options     []string `json:"options,omitempty"`
	Min         *int     `json:"min,omitempty"`
	Max         *int     `json:"max,omitempty"`
	// ZeroLabel, when set, allows 0 besides Min..Max and names it ("No cap").
	ZeroLabel string  `json:"zero_label,omitempty"`
	Scopes    []Scope `json:"scopes"`
	// Launch marks keys an API integration may override per launch
	// (the last resolution layer, PLAN §6.4).
	Launch bool `json:"launch"`
	// Ref names what a Ref setting points to (RefWebFilter, RefEgressGateway).
	Ref string `json:"ref,omitempty"`
	// NoneLabel names the empty value of a Ref setting ("No filtering").
	NoneLabel string `json:"none_label,omitempty"`
}

// Policy keys.
const (
	MaxSessionsPerUser  = "max_sessions_per_user"
	SessionTimeLimit    = "session_time_limit"
	KeepaliveExpiration = "keepalive_expiration"
	ClipboardUp         = "clipboard_up"
	ClipboardDown       = "clipboard_down"
	ClipboardSeamless   = "clipboard_seamless"
	ClipboardBinary     = "clipboard_binary"
	Uploads             = "uploads"
	Downloads           = "downloads"
	Printing            = "printing"
	Audio               = "audio"
	Microphone          = "microphone"
	Webcam              = "webcam"
	Gamepad             = "gamepad"
	Sudo                = "sudo"
	HardenDesktop       = "harden_desktop"
	Kiosk               = "kiosk"
	AppInstall          = "app_install"

	KeepaliveAction   = "keepalive_expiration_action"
	IdleDisconnect    = "idle_disconnect"
	Sharing           = "sharing"
	SharingLinks      = "sharing_links"
	SharingGuestLinks = "sharing_guest_links"
	SharingMaxLife    = "sharing_max_lifetime"
	Require2FA        = "require_2fa"
	StreamingEncoder  = "streaming_encoder"
	MaxFramerate      = "max_framerate"
	MaxVideoBitrate   = "max_video_bitrate"
	MultiMonitor      = "multi_monitor"
	Watermark         = "watermark"
	WatermarkLocation = "watermark_location"
	InternetAccess    = "internet_access"

	WebFilter        = "web_filter"
	EgressGateway    = "egress_gateway"
	EgressUserChoice = "egress_user_choice"

	Recording          = "recording"
	RecordingRetention = "recording_retention_days"
	RecordingNotice    = "recording_notice"

	UsageHoursDay   = "usage_hours_day"
	UsageHoursWeek  = "usage_hours_week"
	UsageHoursMonth = "usage_hours_month"
	UsageHoursTotal = "usage_hours_total"
	UsageLimitScope = "usage_limit_scope"

	Zone           = "zone"
	ZoneRestrict   = "zone_restrict"
	ZoneUserChoice = "zone_user_choice"

	StorageMappings        = "storage_mappings"
	StorageUserMappings    = "storage_user_mappings"
	StorageMaxUserMappings = "storage_max_user_mappings"
	StorageReadOnly        = "storage_read_only"
)

// Usage limit scopes: each user has their own budget, or a group's members share one.
const (
	UsageScopeUser  = "user"
	UsageScopeGroup = "group"
)

// Keepalive expiration actions.
const (
	ActionDelete = "delete"
	ActionStop   = "stop"
	ActionPause  = "pause"
)

// Sharing levels.
const (
	SharingOff     = "off"
	SharingView    = "view"
	SharingControl = "control"
)

const (
	catSessions  = "Sessions"
	catClipboard = "Clipboard & files"
	catDevices   = "Devices"
	catDesktop   = "Desktop"
	catSharing   = "Sharing"
	catStreaming = "Streaming"
	catWatermark = "Watermark"
	catNetwork   = "Network"
	catSecurity  = "Security"
	catRecording = "Recording"
	catUsage     = "Usage limits"
	catPlacement = "Placement"
	catStorage   = "Storage"
)

func ip(i int) *int { return &i }

var all = []Scope{ScopeSystem, ScopeGroup, ScopeWorkspace}

// Defs is the registry, in display order.
var Defs = []Def{
	{Key: MaxSessionsPerUser, Type: Int, Category: catSessions, Default: 2, Min: ip(1), Max: ip(100),
		Label:       "Max sessions per user",
		Description: "How many sessions a user may run at once. With several groups, the user's highest-priority group that sets it wins.",
		Scopes:      []Scope{ScopeSystem, ScopeGroup}},
	{Key: SessionTimeLimit, Type: Int, Category: catSessions, Default: 0, Min: ip(0), Max: ip(30 * 86400), Unit: "seconds",
		Label:       "Session time limit",
		Description: "Delete a session this long after it was created, whether or not it is in use. 0 = no limit.",
		Scopes:      all, Launch: true},
	{Key: KeepaliveExpiration, Type: Int, Category: catSessions, Default: 3600, Min: ip(60), Max: ip(30 * 86400), Unit: "seconds",
		Label:       "Keepalive expiration",
		Description: "Apply the keepalive action (delete, stop or pause) after no browser has been connected to a session for this long.",
		Scopes:      all, Launch: true},
	{Key: KeepaliveAction, Type: Enum, Category: catSessions, Default: ActionDelete,
		Options:     []string{ActionDelete, ActionStop, ActionPause},
		Label:       "Keepalive action",
		Description: "What happens when keepalive expires: delete the session, stop its container (files kept, start again later), or pause it (memory kept, resumes instantly).",
		Scopes:      all, Launch: true},
	{Key: IdleDisconnect, Type: Int, Category: catSessions, Default: 0, Min: ip(60), Max: ip(7 * 86400), Unit: "seconds",
		ZeroLabel:   "Off",
		Label:       "Idle disconnect",
		Description: "Disconnect browsers after no keyboard, mouse, touch or gamepad input for this long. The session keeps running; the keepalive countdown starts. 0 = off.",
		Scopes:      all, Launch: true},

	{Key: ClipboardUp, Type: Bool, Category: catClipboard, Default: true,
		Label: "Clipboard: local → session", Description: "Allow pasting from the user's device into the session.", Scopes: all},
	{Key: ClipboardDown, Type: Bool, Category: catClipboard, Default: true,
		Label: "Clipboard: session → local", Description: "Allow copying from the session to the user's device.", Scopes: all},
	{Key: ClipboardSeamless, Type: Bool, Category: catClipboard, Default: true,
		Label:       "Seamless clipboard",
		Description: "Sync the clipboard automatically. Off: content moves only through the side panel's clipboard box. Directions above still apply.",
		Scopes:      all},
	{Key: ClipboardBinary, Type: Bool, Category: catClipboard, Default: true,
		Label: "Binary clipboard", Description: "Allow images and other binary data on the clipboard.", Scopes: all},
	{Key: Uploads, Type: Bool, Category: catClipboard, Default: true,
		Label: "File uploads", Description: "Allow uploading files from the user's device into the session.", Scopes: all},
	{Key: Downloads, Type: Bool, Category: catClipboard, Default: true,
		Label: "File downloads", Description: "Allow downloading files from the session.", Scopes: all},
	{Key: Printing, Type: Bool, Category: catClipboard, Default: true,
		Label: "Printing", Description: "Hand documents printed in the session to the browser as PDFs.", Scopes: all},

	{Key: Audio, Type: Bool, Category: catDevices, Default: true,
		Label: "Audio", Description: "Stream sound from the session. Off also disables the microphone.", Scopes: all},
	{Key: Microphone, Type: Bool, Category: catDevices, Default: false,
		Label: "Microphone", Description: "Allow forwarding the user's microphone into the session.", Scopes: all},
	{Key: Webcam, Type: Bool, Category: catDevices, Default: false,
		Label: "Webcam", Description: "Allow forwarding the user's camera into the session.", Scopes: all},
	{Key: Gamepad, Type: Bool, Category: catDevices, Default: true,
		Label: "Gamepads", Description: "Allow gamepad input.", Scopes: all},

	{Key: Sudo, Type: Bool, Category: catDesktop, Default: false,
		Label:       "Sudo",
		Description: "Let the session user run sudo. Hardened desktops never get sudo.",
		Scopes:      all},
	{Key: HardenDesktop, Type: Bool, Category: catDesktop, Default: false,
		Label:       "Harden desktop",
		Description: "Disable terminals, sudo and xdg-open/exo-open in the session (HARDEN_DESKTOP).",
		Scopes:      all},
	{Key: Kiosk, Type: Bool, Category: catDesktop, Default: false,
		Label:       "Kiosk mode",
		Description: "Single-app images only: keep the app maximized and restart it when closed; no window menus, key binds or close button.",
		Scopes:      all},
	{Key: AppInstall, Type: Bool, Category: catDesktop, Default: false,
		Label:       "App installer",
		Description: "Show the Selkies Apps panel, which installs extra apps (proot-apps) into the user's home. It works by letting the web client run commands in the session, so it stays off with kiosk mode or a hardened desktop.",
		Scopes:      all},

	{Key: Sharing, Type: Enum, Category: catSharing, Default: SharingOff,
		Options:     []string{SharingOff, SharingView, SharingControl},
		Label:       "Session sharing",
		Description: "Let owners share their sessions with other people: off, view only, or also full control (keyboard and mouse).",
		Scopes:      all},
	{Key: SharingLinks, Type: Bool, Category: catSharing, Default: false,
		Label:       "Share links",
		Description: "Allow sharing by link: anyone signed in to webtopUI who has the link can join. Off: owners share with named users only.",
		Scopes:      all},
	{Key: SharingGuestLinks, Type: Bool, Category: catSharing, Default: false,
		Label:       "Guest links",
		Description: "Allow share links that work without signing in. Needs share links.",
		Scopes:      all},
	{Key: SharingMaxLife, Type: Int, Category: catSharing, Default: 86400, Min: ip(300), Max: ip(30 * 86400), Unit: "seconds",
		Label:       "Share lifetime",
		Description: "Longest a share may last before it is revoked automatically.",
		Scopes:      all},

	{Key: StreamingEncoder, Type: Enum, Category: catStreaming, Default: "any",
		Options:     []string{"any", "h264enc", "h265enc", "vp8enc", "vp9enc", "av1enc", "jpeg"},
		Label:       "Video encoder",
		Description: "Lock the stream to one encoder. Any: the client picks among those the host supports.",
		Scopes:      all, Launch: true},
	{Key: MaxFramerate, Type: Int, Category: catStreaming, Default: 0, Min: ip(8), Max: ip(240), Unit: "fps",
		ZeroLabel:   "No cap",
		Label:       "Frame rate cap",
		Description: "Highest frame rate the client may choose.",
		Scopes:      all, Launch: true},
	{Key: MaxVideoBitrate, Type: Int, Category: catStreaming, Default: 0, Min: ip(100), Max: ip(1000000), Unit: "kbps",
		ZeroLabel:   "No cap",
		Label:       "Bitrate cap",
		Description: "Highest video bitrate the client may choose.",
		Scopes:      all, Launch: true},
	{Key: MultiMonitor, Type: Bool, Category: catStreaming, Default: true,
		Label:       "Multiple monitors",
		Description: "Allow opening a second display in another browser window.",
		Scopes:      all, Launch: true},

	{Key: Watermark, Type: Bool, Category: catWatermark, Default: false,
		Label:       "Watermark",
		Description: "Burn the user's name, address and the launch time into the streamed picture, so screenshots and photos can be traced.",
		Scopes:      all, Launch: true},
	{Key: WatermarkLocation, Type: Enum, Category: catWatermark, Default: "animated",
		Options:     []string{"top_left", "top_right", "bottom_left", "bottom_right", "center", "animated"},
		Label:       "Watermark position",
		Description: "Where the watermark sits; animated moves it around the screen.",
		Scopes:      all, Launch: true},

	{Key: InternetAccess, Type: Bool, Category: catNetwork, Default: true,
		Label:       "Internet access",
		Description: "Off: the session's own network has no route out; it reaches only the Docker networks its workspace joins.",
		Scopes:      all},

	{Key: WebFilter, Type: Ref, Ref: RefWebFilter, Category: catNetwork, Default: "", NoneLabel: "No filtering",
		Label:       "Web filter",
		Description: "Filter the session's web traffic with this policy (allow and deny lists, categories, safe search). Traffic then leaves only through webtopUI's filtering proxy; other protocols have no route out.",
		Scopes:      all},
	{Key: EgressGateway, Type: Ref, Ref: RefEgressGateway, Category: catNetwork, Default: "", NoneLabel: "Direct",
		Label:       "Egress gateway",
		Description: "Send the session's internet traffic through this VPN or proxy gateway. Direct: through the Docker host.",
		Scopes:      all},
	{Key: EgressUserChoice, Type: Bool, Category: catNetwork, Default: false,
		Label:       "Users choose the gateway",
		Description: "Let users pick, at launch, one of the user-selectable gateways assigned to their groups instead of the gateway above.",
		Scopes:      all},

	{Key: Recording, Type: Bool, Category: catRecording, Default: false,
		Label:       "Record sessions",
		Description: "Record the session's screen (video, no sound) from launch to the end. A session that cannot be recorded does not start.",
		Scopes:      all},
	{Key: RecordingRetention, Type: Int, Category: catRecording, Default: 90, Min: ip(1), Max: ip(3650), Unit: "days",
		ZeroLabel:   "Keep forever",
		Label:       "Keep recordings for",
		Description: "Delete recordings this many days after they end.",
		Scopes:      all},
	{Key: RecordingNotice, Type: Bool, Category: catRecording, Default: true,
		Label:       "Tell users",
		Description: "Show a notice on the dashboard and the session page that the session is recorded.",
		Scopes:      all},

	{Key: UsageHoursDay, Type: Int, Category: catUsage, Default: 0, Min: ip(1), Max: ip(24), Unit: "hours",
		ZeroLabel:   "No limit",
		Label:       "Hours per day",
		Description: "Running time allowed per calendar day. Sessions that reach it are deleted; launches are refused until the next day.",
		Scopes:      []Scope{ScopeSystem, ScopeGroup}},
	{Key: UsageHoursWeek, Type: Int, Category: catUsage, Default: 0, Min: ip(1), Max: ip(168), Unit: "hours",
		ZeroLabel:   "No limit",
		Label:       "Hours per week",
		Description: "Running time allowed per week (Monday to Sunday).",
		Scopes:      []Scope{ScopeSystem, ScopeGroup}},
	{Key: UsageHoursMonth, Type: Int, Category: catUsage, Default: 0, Min: ip(1), Max: ip(744), Unit: "hours",
		ZeroLabel:   "No limit",
		Label:       "Hours per month",
		Description: "Running time allowed per calendar month.",
		Scopes:      []Scope{ScopeSystem, ScopeGroup}},
	{Key: UsageHoursTotal, Type: Int, Category: catUsage, Default: 0, Min: ip(1), Max: ip(1000000), Unit: "hours",
		ZeroLabel:   "No limit",
		Label:       "Hours in total",
		Description: "Running time allowed in total.",
		Scopes:      []Scope{ScopeSystem, ScopeGroup}},
	{Key: UsageLimitScope, Type: Enum, Category: catUsage, Default: UsageScopeUser,
		Options:     []string{UsageScopeUser, UsageScopeGroup},
		Label:       "Count usage per",
		Description: "user: every user has the hours above. group: the members of the group that sets the limits share them. Running time counts while a session is ready (not paused or stopped).",
		Scopes:      []Scope{ScopeSystem, ScopeGroup}},

	{Key: Zone, Type: Ref, Ref: RefZone, Category: catPlacement, Default: "", NoneLabel: "Any zone",
		Label:       "Zone",
		Description: "Run sessions on hosts of this zone when one has room (with the user's choice, if allowed, first). Any zone: the zone of the manager replica the user reached, then any host.",
		Scopes:      all},
	{Key: ZoneRestrict, Type: Bool, Category: catPlacement, Default: false,
		Label:       "Only in this zone",
		Description: "Fail the launch rather than run the session in another zone when the zone above is full or offline (data residency).",
		Scopes:      all},
	{Key: ZoneUserChoice, Type: Bool, Category: catPlacement, Default: false,
		Label:       "Users choose the zone",
		Description: "Let users pick the zone at launch (the zone setting above still restricts them when it is enforced).",
		Scopes:      all},

	{Key: StorageMappings, Type: Bool, Category: catStorage, Default: true,
		Label:       "Mount cloud storage",
		Description: "Mount the storage mappings (S3, WebDAV, Nextcloud, Google Drive, OneDrive, Dropbox) of the user, their groups and the workspace into sessions.",
		Scopes:      all},
	{Key: StorageUserMappings, Type: Bool, Category: catStorage, Default: false,
		Label:       "Users add their own storage",
		Description: "Let users map storage providers that allow it to their sessions from their account settings.",
		Scopes:      []Scope{ScopeSystem, ScopeGroup}},
	{Key: StorageMaxUserMappings, Type: Int, Category: catStorage, Default: 5, Min: ip(1), Max: ip(50),
		Label:       "Own mappings per user",
		Description: "How many storage mappings a user may add for themselves.",
		Scopes:      []Scope{ScopeSystem, ScopeGroup}},
	{Key: StorageReadOnly, Type: Bool, Category: catStorage, Default: false,
		Label:       "Storage is read-only",
		Description: "Mount every storage mapping read-only in the session (data can be opened but not written back).",
		Scopes:      all},

	{Key: Require2FA, Type: Bool, Category: catSecurity, Default: false,
		Label:       "Require two-factor authentication",
		Description: "Users must sign in with a second factor (authenticator app or security key) and enroll one at their next sign-in. Applies to local and LDAP accounts; OIDC and SAML sign-ins rely on the identity provider.",
		Scopes:      []Scope{ScopeSystem, ScopeGroup}},
}

var byKey = func() map[string]*Def {
	m := make(map[string]*Def, len(Defs))
	for i := range Defs {
		m[Defs[i].Key] = &Defs[i]
	}
	return m
}()

// Lookup returns the definition of key.
func Lookup(key string) (*Def, bool) {
	d, ok := byKey[key]
	return d, ok
}

func (d *Def) allowed(s Scope) bool {
	for _, x := range d.Scopes {
		if x == s {
			return true
		}
	}
	return false
}

// Values maps policy keys to bool, int or string values.
type Values map[string]any

// Validate checks raw (as decoded from JSON) for scope and returns normalized
// values. Unknown keys, wrong types and out-of-range values are errors.
func Validate(scope Scope, raw map[string]any) (Values, map[string]string) {
	out := Values{}
	errs := map[string]string{}
	for k, v := range raw {
		d, ok := byKey[k]
		if !ok {
			errs[k] = "unknown setting"
			continue
		}
		if !d.allowed(scope) {
			errs[k] = fmt.Sprintf("cannot be set at %s level", scope)
			continue
		}
		nv, err := d.normalize(v)
		if err != nil {
			errs[k] = err.Error()
			continue
		}
		out[k] = nv
	}
	if len(errs) == 0 {
		errs = nil
	}
	return out, errs
}

func (d *Def) normalize(v any) (any, error) {
	switch d.Type {
	case Bool:
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("must be true or false")
		}
		return b, nil
	case Int:
		var n int
		switch x := v.(type) {
		case float64:
			if x != math.Trunc(x) || math.Abs(x) > 1<<31 {
				return nil, fmt.Errorf("must be a whole number")
			}
			n = int(x)
		case int:
			n = x
		case int64:
			n = int(x)
		case json.Number:
			i, err := x.Int64()
			if err != nil {
				return nil, fmt.Errorf("must be a whole number")
			}
			n = int(i)
		default:
			return nil, fmt.Errorf("must be a number")
		}
		if n == 0 && d.ZeroLabel != "" {
			return 0, nil
		}
		if d.Min != nil && n < *d.Min {
			return nil, fmt.Errorf("must be at least %d", *d.Min)
		}
		if d.Max != nil && n > *d.Max {
			return nil, fmt.Errorf("must be at most %d", *d.Max)
		}
		return n, nil
	case Enum:
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("must be a string")
		}
		for _, o := range d.Options {
			if o == s {
				return s, nil
			}
		}
		return nil, fmt.Errorf("must be one of %v", d.Options)
	case Ref:
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("must be a string")
		}
		if s != "" && !uuidRe.MatchString(s) {
			return nil, fmt.Errorf("must be an id or empty")
		}
		return s, nil
	}
	return nil, fmt.Errorf("unsupported type")
}

// Sanitize drops keys that are unknown, not allowed at scope, or invalid. It
// is used on values read back from the database, so a removed key or a
// tightened range never breaks a launch.
func Sanitize(scope Scope, v map[string]any) Values {
	out := Values{}
	for k, val := range v {
		d, ok := byKey[k]
		if !ok || !d.allowed(scope) {
			continue
		}
		if nv, err := d.normalize(val); err == nil {
			out[k] = nv
		}
	}
	return out
}

// SanitizeKnown keeps every known, valid key regardless of scope (for
// resolved policies stored with a session).
func SanitizeKnown(v map[string]any) Values {
	out := Values{}
	for k, val := range v {
		if d, ok := byKey[k]; ok {
			if nv, err := d.normalize(val); err == nil {
				out[k] = nv
			}
		}
	}
	return out
}

// GroupValues are the settings of one group the user belongs to.
type GroupValues struct {
	ID       string
	Name     string
	Priority int
	Values   Values
}

// Resolved is the effective policy for one launch.
type Resolved struct {
	Values Values
	// Source tells where each value came from: "default", "system",
	// "group:<name>" or "workspace".
	Source map[string]string
}

// Resolve applies: built-in default → system → groups (the setting from the
// highest-priority group, i.e. the lowest priority number, that defines it) →
// workspace. Group keys only apply when the key allows the group scope, and
// so on.
func Resolve(system Values, groups []GroupValues, workspace Values) Resolved {
	return ResolveLaunch(system, groups, workspace, nil)
}

// ValidateLaunch checks per-launch overrides: only keys marked Launch.
func ValidateLaunch(raw map[string]any) (Values, map[string]string) {
	out := Values{}
	errs := map[string]string{}
	for k, v := range raw {
		d, ok := byKey[k]
		if !ok {
			errs[k] = "unknown setting"
			continue
		}
		if !d.Launch {
			errs[k] = "cannot be overridden at launch"
			continue
		}
		nv, err := d.normalize(v)
		if err != nil {
			errs[k] = err.Error()
			continue
		}
		out[k] = nv
	}
	if len(errs) == 0 {
		errs = nil
	}
	return out, errs
}

// ResolveLaunch is Resolve plus a last layer of per-launch overrides, which
// only applies to keys marked Launch (validated by ValidateLaunch).
func ResolveLaunch(system Values, groups []GroupValues, workspace, launch Values) Resolved {
	r := Resolved{Values: Values{}, Source: map[string]string{}}
	sorted := append([]GroupValues(nil), groups...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Priority != sorted[j].Priority {
			return sorted[i].Priority < sorted[j].Priority
		}
		return sorted[i].Name < sorted[j].Name
	})
	for _, d := range Defs {
		r.Values[d.Key], r.Source[d.Key] = d.Default, "default"
		if v, ok := system[d.Key]; ok && d.allowed(ScopeSystem) {
			r.Values[d.Key], r.Source[d.Key] = v, "system"
		}
		if d.allowed(ScopeGroup) {
			for _, g := range sorted {
				if v, ok := g.Values[d.Key]; ok {
					r.Values[d.Key], r.Source[d.Key] = v, "group:"+g.Name
					break
				}
			}
		}
		if v, ok := workspace[d.Key]; ok && d.allowed(ScopeWorkspace) {
			r.Values[d.Key], r.Source[d.Key] = v, "workspace"
		}
		if v, ok := launch[d.Key]; ok && d.Launch {
			r.Values[d.Key], r.Source[d.Key] = v, "launch"
		}
	}
	return r
}

// String returns a string value ("" if missing or of another type).
func (r Resolved) String(k string) string { s, _ := r.Values[k].(string); return s }

// FromValues wraps stored resolved values (sessions.resolved_policy), filling
// keys added since the session launched with their defaults.
func FromValues(v Values) Resolved {
	r := Resolved{Values: Values{}, Source: map[string]string{}}
	for _, d := range Defs {
		if x, ok := v[d.Key]; ok {
			r.Values[d.Key] = x
		} else {
			r.Values[d.Key] = d.Default
		}
	}
	return r
}

// Refs lists the ids of kind ref that values point to (for "is it in use" checks).
func Refs(v Values, ref string) []string {
	var out []string
	for _, d := range Defs {
		if d.Type == Ref && d.Ref == ref {
			if s, _ := v[d.Key].(string); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// Bool returns a bool value (false if missing or of another type).
func (r Resolved) Bool(k string) bool { b, _ := r.Values[k].(bool); return b }

// Int returns an int value (0 if missing or of another type).
func (r Resolved) Int(k string) int {
	switch x := r.Values[k].(type) {
	case int:
		return x
	case float64:
		return int(x)
	}
	return 0
}
