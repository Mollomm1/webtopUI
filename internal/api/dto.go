package api

import (
	"context"
	"time"

	"webtopui/internal/policy"
	"webtopui/internal/sessions"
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

	Realm        string            `json:"realm"`
	ProviderID   *string           `json:"provider_id"`
	ProviderName *string           `json:"provider_name"`
	Attributes   map[string]string `json:"attributes"`
	MFA          mfaSummary        `json:"mfa"`
}

type mfaSummary struct {
	TOTP          bool `json:"totp"`
	WebAuthn      int  `json:"webauthn"`
	RecoveryCodes int  `json:"recovery_codes"`
}

func toUserJSON(u *store.User) userJSON {
	j := userJSON{
		ID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Email: u.Email, Role: u.Role,
		Disabled: u.Disabled, Locked: u.Locked(time.Now()), MustChangePassword: u.MustChangePassword,
		CreatedAt: u.CreatedAt, LastLoginAt: u.LastLoginAt, GroupIDs: u.GroupIDs,
		Realm: u.Realm, ProviderID: u.ProviderID, ProviderName: u.ProviderName, Attributes: u.Attributes,
		MFA: mfaSummary{TOTP: u.TOTPSecretEnc != nil, WebAuthn: u.WebAuthnCount, RecoveryCodes: u.RecoveryCount},
	}
	if j.Attributes == nil {
		j.Attributes = map[string]string{}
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
	ID           string               `json:"id"`
	Name         string               `json:"name"`
	Description  string               `json:"description"`
	Priority     int                  `json:"priority"`
	AutoAddUsers bool                 `json:"auto_add_users"`
	IsSystem     bool                 `json:"is_system"`
	Settings     policy.Values        `json:"settings"`
	MemberIDs    []string             `json:"member_ids"`
	WorkspaceIDs []string             `json:"workspace_ids"`
	RoleIDs      []string             `json:"role_ids"`
	SSOMappings  []store.GroupMapping `json:"sso_mappings"`
	CreatedAt    time.Time            `json:"created_at"`
}

func toGroupJSON(g *store.Group) groupJSON {
	j := groupJSON{ID: g.ID, Name: g.Name, Description: g.Description, Priority: g.Priority,
		AutoAddUsers: g.AutoAddUsers, IsSystem: g.IsSystem, Settings: g.Settings, MemberIDs: g.MemberIDs,
		WorkspaceIDs: g.WorkspaceIDs, RoleIDs: g.RoleIDs, SSOMappings: g.SSOMappings, CreatedAt: g.CreatedAt}
	if j.RoleIDs == nil {
		j.RoleIDs = []string{}
	}
	if j.SSOMappings == nil {
		j.SSOMappings = []store.GroupMapping{}
	}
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
	ID            string              `json:"id"`
	Name          string              `json:"name"`
	Description   string              `json:"description"`
	Categories    []string            `json:"categories"`
	ThumbnailURL  string              `json:"thumbnail_url"`
	Family        string              `json:"family"`
	Available     bool                `json:"available"`
	Kind          string              `json:"kind"`
	LinkURL       string              `json:"link_url"`
	Banner        store.Banner        `json:"banner"`
	LaunchForm    []store.LaunchField `json:"launch_form"`
	NetworkChoice string              `json:"network_choice"`
	Networks      []string            `json:"networks"`
	ProfileMode   string              `json:"profile_mode"`
	ProfileExists bool                `json:"profile_exists"`
	Recording     bool                `json:"recording"`
	EgressChoices []egressChoiceJSON  `json:"egress_gateways"`
	EgressDefault *string             `json:"egress_default"`
	// ZoneChoice: the user may pick a zone at launch (GET /zones lists them).
	ZoneChoice bool `json:"zone_choice"`
}

type egressChoiceJSON struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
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

	Access            string            `json:"access"`
	ShareID           *string           `json:"share_id"`
	PausedAt          *time.Time        `json:"paused_at"`
	StoppedAt         *time.Time        `json:"stopped_at"`
	EndedAt           *time.Time        `json:"ended_at"`
	EndReason         *string           `json:"end_reason"`
	Sharing           string            `json:"sharing"`
	SharingLinks      bool              `json:"sharing_links"`
	SharingGuestLinks bool              `json:"sharing_guest_links"`
	CanShare          bool              `json:"can_share"`
	SharesActive      int               `json:"shares_active"`
	Banner            *store.Banner     `json:"banner"`
	PersistentProfile bool              `json:"persistent_profile"`
	Network           *string           `json:"network"`
	IdleDisconnect    int               `json:"idle_disconnect"`
	LaunchValues      map[string]string `json:"launch_values"`
	Recording         bool              `json:"recording"`
	RecordingNotice   bool              `json:"recording_notice"`
	WebFiltered       bool              `json:"web_filtered"`
	EgressGateway     *string           `json:"egress_gateway"`
	Runtime           string            `json:"runtime"`
	Screenshot        bool              `json:"screenshot"`
	// HostID and ZoneID: where the session runs (admins only).
	HostID *string `json:"host_id,omitempty"`
	ZoneID *string `json:"zone_id,omitempty"`
}

// toSessionJSON renders s for a caller with access (owner, controller,
// viewer or admin); p is the caller's share when it is a participant.
func (a *API) toSessionJSON(ctx context.Context, s *store.Session, access string, p *store.Participant, withPolicy bool) sessionJSON {
	conns := a.mgr.Tracker.Count(s.ID)
	j := sessionJSON{
		ID: s.ID, WorkspaceID: s.WorkspaceID, WorkspaceName: s.WorkspaceName, ThumbnailURL: s.ThumbnailURL,
		UserID: s.UserID, Username: s.Username, State: s.State, Error: s.Error, CreatedAt: s.CreatedAt,
		ReadyAt: s.ReadyAt, Connections: conns, Language: s.Language, Timezone: s.Timezone,
		Access: access, PausedAt: s.PausedAt, StoppedAt: s.StoppedAt, EndedAt: s.EndedAt, EndReason: s.EndReason,
		PersistentProfile: s.ProfileVolume != "", Network: s.Network, LaunchValues: map[string]string{},
	}
	if p != nil {
		j.ShareID = &p.ID
	}
	if s.State == store.StateReady {
		la := s.LastActivityAt
		j.LastActivityAt = &la
		j.ExpiresAt = s.ExpiresAt(conns > 0)
	}
	if s.Banner.Text != "" {
		b := s.Banner
		j.Banner = &b
	}
	r := policy.FromValues(s.ResolvedPolicy)
	j.Sharing, j.SharingLinks, j.SharingGuestLinks = r.String(policy.Sharing), r.Bool(policy.SharingLinks), r.Bool(policy.SharingGuestLinks)
	if !s.Secure() {
		j.Sharing = policy.SharingOff
	}
	j.IdleDisconnect = r.Int(policy.IdleDisconnect)
	j.Recording = s.Recording
	j.RecordingNotice = s.Recording && r.Bool(policy.RecordingNotice)
	j.WebFiltered = s.WebFilterID != nil
	if s.EgressGatewayID != nil {
		name := a.gatewayName(ctx, *s.EgressGatewayID)
		j.EgressGateway = &name
	}
	j.Runtime = s.Runtime
	j.Screenshot = sessions.CanScreenshot(s)
	j.CanShare = access == accessOwner && j.Sharing != policy.SharingOff && s.Running()
	if access == accessAdmin {
		h := s.HostID
		j.HostID, j.ZoneID = &h, s.ZoneID
	}
	if access == accessOwner || access == accessAdmin {
		if s.LaunchValues != nil {
			j.LaunchValues = s.LaunchValues
		}
		if s.Secure() && s.Running() {
			if n, err := a.st.CountActiveShares(ctx, s.ID); err == nil {
				j.SharesActive = n
			}
		}
	}
	if withPolicy {
		j.Policy = s.ResolvedPolicy
	}
	return j
}
