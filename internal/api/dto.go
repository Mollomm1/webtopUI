package api

import (
	"time"

	"webtopui/internal/policy"
	"webtopui/internal/store"
)

type userJSON struct {
	ID                 string     `json:"id"`
	Username           string     `json:"username"`
	DisplayName        string     `json:"display_name"`
	Email              string     `json:"email"`
	Role               string     `json:"role"`
	Disabled           bool       `json:"disabled"`
	Locked             bool       `json:"locked"`
	LockedUntil        *time.Time `json:"locked_until"`
	MustChangePassword bool       `json:"must_change_password"`
	CreatedAt          time.Time  `json:"created_at"`
	LastLoginAt        *time.Time `json:"last_login_at"`
	GroupIDs           []string   `json:"group_ids"`
}

func toUserJSON(u *store.User) userJSON {
	j := userJSON{
		ID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Email: u.Email, Role: u.Role,
		Disabled: u.Disabled, Locked: u.Locked(time.Now()), MustChangePassword: u.MustChangePassword,
		CreatedAt: u.CreatedAt, LastLoginAt: u.LastLoginAt, GroupIDs: u.GroupIDs,
	}
	if j.Locked {
		j.LockedUntil = u.LockedUntil
	}
	if j.GroupIDs == nil {
		j.GroupIDs = []string{}
	}
	return j
}

type groupJSON struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Description  string        `json:"description"`
	Priority     int           `json:"priority"`
	AutoAddUsers bool          `json:"auto_add_users"`
	IsSystem     bool          `json:"is_system"`
	Settings     policy.Values `json:"settings"`
	MemberIDs    []string      `json:"member_ids"`
	WorkspaceIDs []string      `json:"workspace_ids"`
	CreatedAt    time.Time     `json:"created_at"`
}

func toGroupJSON(g *store.Group) groupJSON {
	j := groupJSON{ID: g.ID, Name: g.Name, Description: g.Description, Priority: g.Priority,
		AutoAddUsers: g.AutoAddUsers, IsSystem: g.IsSystem, Settings: g.Settings, MemberIDs: g.MemberIDs,
		WorkspaceIDs: g.WorkspaceIDs, CreatedAt: g.CreatedAt}
	if j.Settings == nil {
		j.Settings = policy.Values{}
	}
	if j.MemberIDs == nil {
		j.MemberIDs = []string{}
	}
	if j.WorkspaceIDs == nil {
		j.WorkspaceIDs = []string{}
	}
	return j
}

type workspaceJSON struct {
	*store.Workspace
	UpdateAvailable bool             `json:"update_available"`
	CompatWarnings  []policy.Warning `json:"compat_warnings"`
}

type catalogItemJSON struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Categories   []string `json:"categories"`
	ThumbnailURL string   `json:"thumbnail_url"`
	Family       string   `json:"family"`
	Available    bool     `json:"available"`
}

type sessionJSON struct {
	ID             string        `json:"id"`
	WorkspaceID    *string       `json:"workspace_id"`
	WorkspaceName  string        `json:"workspace_name"`
	ThumbnailURL   string        `json:"thumbnail_url"`
	UserID         string        `json:"user_id"`
	Username       string        `json:"username"`
	State          string        `json:"state"`
	Error          *string       `json:"error"`
	CreatedAt      time.Time     `json:"created_at"`
	ReadyAt        *time.Time    `json:"ready_at"`
	LastActivityAt *time.Time    `json:"last_activity_at"`
	ExpiresAt      *time.Time    `json:"expires_at"`
	Connections    int           `json:"connections"`
	Language       string        `json:"language"`
	Timezone       string        `json:"timezone"`
	Policy         policy.Values `json:"policy,omitempty"`
}

func (a *API) toSessionJSON(s *store.Session, withPolicy bool) sessionJSON {
	conns := a.mgr.Tracker.Count(s.ID)
	j := sessionJSON{
		ID: s.ID, WorkspaceID: s.WorkspaceID, WorkspaceName: s.WorkspaceName, ThumbnailURL: s.ThumbnailURL,
		UserID: s.UserID, Username: s.Username, State: s.State, Error: s.Error, CreatedAt: s.CreatedAt,
		ReadyAt: s.ReadyAt, Connections: conns, Language: s.Language, Timezone: s.Timezone,
	}
	if s.State == store.StateReady {
		la := s.LastActivityAt
		j.LastActivityAt = &la
		j.ExpiresAt = s.ExpiresAt(conns > 0)
	}
	if withPolicy {
		j.Policy = s.ResolvedPolicy
	}
	return j
}
