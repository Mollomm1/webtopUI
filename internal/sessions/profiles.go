package sessions

import (
	"context"
	"errors"

	"webtopui/internal/store"
)

// ErrProfileInUse means a session still mounts the profile.
var ErrProfileInUse = errors.New("profile in use by a session")

// Profile is a persistent profile with its workspace and user names.
type Profile struct {
	WorkspaceID   string  `json:"workspace_id"`
	WorkspaceName string  `json:"workspace_name"`
	UserID        string  `json:"user_id"`
	Username      string  `json:"username"`
	Volume        string  `json:"volume"`
	CreatedAt     *string `json:"created_at"`
	InUse         bool    `json:"in_use"`
}

// Profiles lists persistent profiles (of one user when userID is set).
func (m *Manager) Profiles(ctx context.Context, userID string) ([]Profile, error) {
	ps, err := m.rt.Profiles(ctx, userID)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	users := map[string]string{}
	out := make([]Profile, 0, len(ps))
	for _, p := range ps {
		if _, ok := names[p.WorkspaceID]; !ok {
			if ws, err := m.st.GetWorkspace(ctx, p.WorkspaceID); err == nil {
				names[p.WorkspaceID] = ws.Name
			} else {
				names[p.WorkspaceID] = "(deleted workspace)"
			}
		}
		if _, ok := users[p.UserID]; !ok {
			if u, err := m.st.GetUser(ctx, p.UserID); err == nil {
				users[p.UserID] = u.Username
			}
		}
		inUse, err := m.st.ProfileInUse(ctx, p.Volume)
		if err != nil {
			return nil, err
		}
		x := Profile{WorkspaceID: p.WorkspaceID, WorkspaceName: names[p.WorkspaceID], UserID: p.UserID,
			Username: users[p.UserID], Volume: p.Volume, InUse: inUse}
		if p.CreatedAt != "" {
			c := p.CreatedAt
			x.CreatedAt = &c
		}
		out = append(out, x)
	}
	return out, nil
}

// ResetProfile deletes a user's persistent profile of a workspace.
func (m *Manager) ResetProfile(ctx context.Context, userID, workspaceID string) error {
	name := m.rt.ProfileVolumeName(userID, workspaceID)
	inUse, err := m.st.ProfileInUse(ctx, name)
	if err != nil {
		return err
	}
	if inUse {
		return ErrProfileInUse
	}
	ps, err := m.rt.Profiles(ctx, userID)
	if err != nil {
		return err
	}
	for _, p := range ps {
		if p.Volume == name {
			return m.rt.RemoveProfile(ctx, name)
		}
	}
	return store.ErrNotFound
}
