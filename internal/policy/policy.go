// Package policy is the settings registry (PLAN §6.4): every policy key with
// its type, default and allowed scopes, plus resolution across
// system → groups → workspace and translation to Selkies container env (§6.5).
package policy

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
)

type Kind string

const (
	Bool Kind = "bool"
	Int  Kind = "int"
	Enum Kind = "enum"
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
	Scopes      []Scope  `json:"scopes"`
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
)

const (
	catSessions  = "Sessions"
	catClipboard = "Clipboard & files"
	catDevices   = "Devices"
	catDesktop   = "Desktop"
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
		Scopes:      all},
	{Key: KeepaliveExpiration, Type: Int, Category: catSessions, Default: 3600, Min: ip(60), Max: ip(30 * 86400), Unit: "seconds",
		Label:       "Keepalive expiration",
		Description: "Delete a session after no browser has been connected to it for this long.",
		Scopes:      all},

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
	}
	return r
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
