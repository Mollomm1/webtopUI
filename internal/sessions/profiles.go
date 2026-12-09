package sessions

import (
	"context"
	"errors"
	"time"

	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// ErrProfileInUse means a session still mounts the profile.
var ErrProfileInUse = errors.New("profile in use by a session")

// Profile is a persistent profile with its workspace and user names: a
// volume on a Docker host, a roaming copy in S3, or both.
type Profile struct {
	WorkspaceID   string  `json:"workspace_id"`
	WorkspaceName string  `json:"workspace_name"`
	UserID        string  `json:"user_id"`
	Username      string  `json:"username"`
	Volume        string  `json:"volume"`
	CreatedAt     *string `json:"created_at"`
	InUse         bool    `json:"in_use"`
	// Storage is host (a volume on HostID) or s3 (roaming).
	Storage string `json:"storage"`
	// HostID is the host of the volume (s3: of the latest local copy).
	HostID string `json:"host_id"`
	// Hosts are the reachable hosts that hold a volume of it.
	Hosts     []string   `json:"hosts"`
	SizeBytes int64      `json:"size_bytes"`
	Version   int        `json:"version"`
	Status    string     `json:"status"`
	Error     string     `json:"error"`
	SyncedAt  *time.Time `json:"synced_at"`
}

// drivers are the reachable Docker hosts.
func (m *Manager) drivers() []*runtime.Driver {
	if m.cl != nil {
		out := []*runtime.Driver{}
		for _, d := range m.cl.Drivers() {
			out = append(out, d)
		}
		return out
	}
	if m.rt != nil {
		return []*runtime.Driver{m.rt}
	}
	return nil
}

// Profiles lists persistent profiles (of one user when userID is set): the
// profile records and the volumes on every reachable host.
func (m *Manager) Profiles(ctx context.Context, userID string) ([]Profile, error) {
	type key struct{ user, ws string }
	byKey := map[key]*Profile{}
	var order []key
	get := func(u, ws string) *Profile {
		k := key{u, ws}
		if p := byKey[k]; p != nil {
			return p
		}
		p := &Profile{UserID: u, WorkspaceID: ws, Volume: runtime.ProfileVolume(m.cfg.Docker.ContainerPrefix, u, ws),
			Storage: store.ProfileStorageHost, Hosts: []string{}}
		byKey[k] = p
		order = append(order, k)
		return p
	}
	recs, err := m.st.ListProfiles(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, r := range recs {
		p := get(r.UserID, r.WorkspaceID)
		p.Storage, p.HostID, p.SizeBytes, p.Version = r.Storage, r.HostID, r.SizeBytes, r.Version
		p.Status, p.Error, p.SyncedAt = r.Status, r.Error, r.SyncedAt
		p.Username, p.WorkspaceName = r.Username, r.WorkspaceName
	}
	for _, d := range m.drivers() {
		vols, err := d.Profiles(ctx, userID)
		if err != nil {
			m.log.Warn("list profile volumes", "host", d.HostID(), "err", err)
			continue
		}
		for _, v := range vols {
			p := get(v.UserID, v.WorkspaceID)
			p.Hosts = append(p.Hosts, d.HostID())
			if p.HostID == "" {
				p.HostID = d.HostID()
			}
			if v.CreatedAt != "" && (p.CreatedAt == nil || d.HostID() == p.HostID) {
				c := v.CreatedAt
				p.CreatedAt = &c
			}
		}
	}
	names := map[string]string{}
	users := map[string]string{}
	out := make([]Profile, 0, len(order))
	for _, k := range order {
		p := byKey[k]
		if p.WorkspaceName == "" {
			if _, ok := names[p.WorkspaceID]; !ok {
				names[p.WorkspaceID] = "(deleted workspace)"
				if ws, err := m.st.GetWorkspace(ctx, p.WorkspaceID); err == nil {
					names[p.WorkspaceID] = ws.Name
				}
			}
			p.WorkspaceName = names[p.WorkspaceID]
		}
		if p.Username == "" {
			if _, ok := users[p.UserID]; !ok {
				if u, err := m.st.GetUser(ctx, p.UserID); err == nil {
					users[p.UserID] = u.Username
				}
			}
			p.Username = users[p.UserID]
		}
		inUse, err := m.st.ProfileInUse(ctx, p.Volume)
		if err != nil {
			return nil, err
		}
		p.InUse = inUse
		out = append(out, *p)
	}
	return out, nil
}
