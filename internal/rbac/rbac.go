// Package rbac declares admin permissions (PLAN §4.4). Roles are named
// permission sets bound to groups; a user holds the union of the roles of
// their groups, and a user with the admin role holds everything ("*").
package rbac

import "sort"

// All grants every permission.
const All = "*"

// Permission keys.
const (
	UsersView           = "users.view"
	UsersManage         = "users.manage"
	GroupsView          = "groups.view"
	GroupsManage        = "groups.manage"
	RolesManage         = "roles.manage"
	WorkspacesView      = "workspaces.view"
	WorkspacesManage    = "workspaces.manage"
	SessionsView        = "sessions.view"
	SessionsManage      = "sessions.manage"
	SessionsShadow      = "sessions.shadow"
	SessionsExec        = "sessions.exec"
	SessionsLaunchOther = "sessions.launch_for_user"
	SettingsView        = "settings.view"
	SettingsManage      = "settings.manage"
	AuthManage          = "auth.manage"
	APIKeysManage       = "api_keys.manage"
	AuditView           = "audit.view"
	DashboardView       = "dashboard.view"
	ReportsView         = "reports.view"
	MetricsView         = "metrics.view"
	RecordingsView      = "recordings.view"
	RecordingsDownload  = "recordings.download"
	RecordingsManage    = "recordings.manage"
	NetworkManage       = "network.manage"
	SIEMManage          = "siem.manage"
	HostsView           = "hosts.view"
	HostsManage         = "hosts.manage"
	StorageManage       = "storage.manage"
)

// Def describes one permission for the admin UI.
type Def struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Category    string `json:"category"`
}

// Defs lists every permission in display order.
var Defs = []Def{
	{All, "Everything", "Full administrator: every permission, including ones added later.", "General"},
	{DashboardView, "View dashboard", "See the admin dashboard and usage numbers.", "General"},
	{AuditView, "View audit log", "Read the audit log, including events reported by desktops.", "General"},
	{ReportsView, "View reports", "Usage, concurrency, per-workspace and per-user reports, and their CSV export.", "General"},
	{MetricsView, "Scrape metrics", "Read the Prometheus /metrics endpoint (for API keys of monitoring systems).", "General"},
	{UsersView, "View users", "List users and their details.", "Users & groups"},
	{UsersManage, "Manage users", "Create, edit, disable and delete users; reset passwords, 2FA and profiles.", "Users & groups"},
	{GroupsView, "View groups and roles", "List groups, their settings, and roles.", "Users & groups"},
	{GroupsManage, "Manage groups", "Create, edit and delete groups, their members and settings.", "Users & groups"},
	{RolesManage, "Manage roles", "Create and edit roles and bind them to groups.", "Users & groups"},
	{WorkspacesView, "View workspaces", "List workspaces and the registry.", "Workspaces"},
	{WorkspacesManage, "Manage workspaces", "Install, edit, pull and delete workspaces.", "Workspaces"},
	{SessionsView, "View sessions", "List running sessions and session history with events.", "Sessions"},
	{SessionsManage, "Manage sessions", "Stop, pause, resume and delete any session; revoke shares.", "Sessions"},
	{SessionsShadow, "Shadow sessions", "Watch or take over any session. Every use is audited.", "Sessions"},
	{SessionsExec, "Run commands in sessions", "Run commands inside session containers.", "Sessions"},
	{SessionsLaunchOther, "Launch for other users", "Launch and connect sessions on behalf of users (API integrations).", "Sessions"},
	{RecordingsView, "Watch recordings", "List session recordings and play them in the browser. Every playback is audited.", "Recordings"},
	{RecordingsDownload, "Download recordings", "Download recording files. Every download is audited.", "Recordings"},
	{RecordingsManage, "Manage recordings", "Delete recordings and change where recordings are stored.", "Recordings"},
	{SettingsView, "View settings", "Read system policies, mappings and branding.", "System"},
	{SettingsManage, "Manage settings", "Change system policies, volume and file mappings, and branding.", "System"},
	{AuthManage, "Manage sign-in", "Configure OIDC, SAML and LDAP identity providers.", "System"},
	{APIKeysManage, "Manage API keys", "Create and revoke API keys.", "System"},
	{NetworkManage, "Manage web filtering and egress", "Create and edit web filter policies, categories and egress gateways.", "System"},
	{SIEMManage, "Manage log forwarding", "Configure syslog, Splunk and HTTP sinks that receive the audit stream.", "System"},
	{HostsView, "View hosts", "List Docker hosts, zones, manager replicas, host metrics and images.", "Infrastructure"},
	{HostsManage, "Manage hosts", "Enroll, drain, revoke and delete hosts; manage zones, join tokens, the scheduler and autoscaling.", "Infrastructure"},
	{StorageManage, "Manage cloud storage", "Configure rclone storage providers (S3, WebDAV, Google Drive, OneDrive, Dropbox) and their mappings.", "Infrastructure"},
}

var known = func() map[string]bool {
	m := map[string]bool{}
	for _, d := range Defs {
		m[d.Key] = true
	}
	return m
}()

// Valid reports whether p is a known permission.
func Valid(p string) bool { return known[p] }

// Set is a set of permissions.
type Set map[string]bool

// NewSet builds a set from keys.
func NewSet(keys ...string) Set {
	s := Set{}
	for _, k := range keys {
		s[k] = true
	}
	return s
}

// Has reports whether the set grants p.
func (s Set) Has(p string) bool { return s[All] || s[p] }

// Covers reports whether the set grants every permission of other
// (anti-escalation: nobody hands out what they do not hold).
func (s Set) Covers(other Set) bool {
	if s[All] {
		return true
	}
	for k := range other {
		if !s[k] {
			return false
		}
	}
	return true
}

// Add merges keys into the set.
func (s Set) Add(keys ...string) {
	for _, k := range keys {
		s[k] = true
	}
}

// List returns the sorted keys.
func (s Set) List() []string {
	out := make([]string, 0, len(s))
	for k := range s {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Any reports whether the set has any permission at all.
func (s Set) Any() bool { return len(s) > 0 }
