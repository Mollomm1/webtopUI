package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"webtopui/internal/policy"
)

type PullProgress struct {
	CurrentBytes int64  `json:"current_bytes"`
	TotalBytes   int64  `json:"total_bytes"`
	Status       string `json:"status,omitempty"`
}

type Workspace struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Description     string        `json:"description"`
	Image           string        `json:"image"`
	ImageDigest     *string       `json:"image_digest"`
	ImageStatus     string        `json:"image_status"`
	ImageError      *string       `json:"image_error"`
	PullProgress    *PullProgress `json:"pull_progress"`
	RemoteDigest    *string       `json:"remote_digest"`
	UpdateCheckedAt *time.Time    `json:"update_checked_at"`
	RegistryID      *string       `json:"registry_id"`
	Family          string        `json:"family"`
	Categories      []string      `json:"categories"`
	ThumbnailURL    string        `json:"thumbnail_url"`
	CPUCores        float64       `json:"cpu_cores"`
	MemoryMB        int           `json:"memory_mb"`
	ShmMB           int           `json:"shm_mb"`
	PidsLimit       int           `json:"pids_limit"`
	// ProfileMode is off, enforced (always a persistent /config) or opt_in (the user chooses at launch).
	ProfileMode string `json:"profile_mode"`
	// GPU is none, dri or nvidia; GPUDevice selects the GPU ("" = default).
	GPU          string `json:"gpu"`
	GPUDevice    string `json:"gpu_device"`
	ForceWayland bool   `json:"force_wayland"`
	// Runtime is the OCI runtime of session containers ("" = Docker default).
	Runtime        string        `json:"runtime"`
	DockerInDocker bool          `json:"docker_in_docker"`
	Enabled        bool          `json:"enabled"`
	Settings       policy.Values `json:"settings"`
	GroupIDs       []string      `json:"group_ids"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`

	Kind          string        `json:"kind"` // container | link
	LinkURL       string        `json:"link_url"`
	Hidden        bool          `json:"hidden"`
	Banner        Banner        `json:"banner"`
	ExecHooks     ExecHooks     `json:"exec_hooks"`
	LaunchForm    []LaunchField `json:"launch_form"`
	RunOverride   RunOverride   `json:"run_override"`
	Networks      []string      `json:"networks"`
	NetworkChoice string        `json:"network_choice"` // all | user

	// HostLabels are labels (key → value) a host must carry to run the workspace.
	HostLabels map[string]string `json:"host_labels"`
	// ProfileStorage is where persistent profiles live: host (a volume on the
	// host that ran the session) or s3 (roaming).
	ProfileStorage string `json:"profile_storage"`
}

// Profile storage.
const (
	ProfileStorageHost = "host"
	ProfileStorageS3   = "s3"
)

// Profile modes.
const (
	ProfileOff      = "off"
	ProfileEnforced = "enforced"
	ProfileOptIn    = "opt_in"
)

// Banner is text shown on the dashboard and session page.
type Banner struct {
	Text  string `json:"text"`
	Level string `json:"level"` // info | warning | critical
}

// Hook is a command the manager runs in a session (docker exec).
type Hook struct {
	Command        string `json:"command"`
	User           string `json:"user"` // root | user
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// ExecHooks run at lifecycle points: first_launch once the desktop is
// ready, assign right after it (with the user's details), go at every connect.
type ExecHooks struct {
	FirstLaunch *Hook `json:"first_launch,omitempty"`
	Assign      *Hook `json:"assign,omitempty"`
	Go          *Hook `json:"go,omitempty"`
}

// LaunchField is one question of a workspace's launch form; the answer goes
// into the container as environment variable Env.
type LaunchField struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Type        string   `json:"type"` // text | select | checkbox
	Options     []string `json:"options"`
	Required    bool     `json:"required"`
	Default     string   `json:"default"`
	Env         string   `json:"env"`
	MaxLength   int      `json:"max_length"`
}

// RunOverride is the validated subset of Docker run options an admin may set.
type RunOverride struct {
	Env        map[string]string `json:"env,omitempty"`
	Hostname   string            `json:"hostname,omitempty"`
	DNS        []string          `json:"dns,omitempty"`
	DNSSearch  []string          `json:"dns_search,omitempty"`
	ExtraHosts []string          `json:"extra_hosts,omitempty"`
	Tmpfs      map[string]string `json:"tmpfs,omitempty"`
}

// UpdateAvailable reports whether the registry has a newer manifest for the tag.
func (w *Workspace) UpdateAvailable() bool {
	return w.ImageDigest != nil && w.RemoteDigest != nil && *w.RemoteDigest != "" && *w.RemoteDigest != *w.ImageDigest
}

const wsCols = `w.id, w.name, w.description, w.image, w.image_digest, w.image_status, w.image_error, w.pull_progress,
	w.remote_digest, w.update_checked_at, w.registry_id, w.family, w.categories, w.thumbnail_url, w.cpu_cores::float8,
	w.memory_mb, w.shm_mb, w.pids_limit, w.profile_mode, w.gpu, w.gpu_device, w.force_wayland, w.enabled,
	w.settings, w.created_at, w.updated_at,
	coalesce((select array_agg(x.group_id::text order by x.group_id) from workspace_groups x where x.workspace_id = w.id), '{}'),
	w.kind, w.link_url, w.hidden, w.banner, w.exec_hooks, w.launch_form, w.run_override, w.networks, w.network_choice,
	w.runtime, w.docker_in_docker, w.host_labels, w.profile_storage`

func scanWorkspace(r pgx.Row) (*Workspace, error) {
	var w Workspace
	var progress, settings, banner, hooks, form, override, labels []byte
	err := r.Scan(&w.ID, &w.Name, &w.Description, &w.Image, &w.ImageDigest, &w.ImageStatus, &w.ImageError, &progress,
		&w.RemoteDigest, &w.UpdateCheckedAt, &w.RegistryID, &w.Family, &w.Categories, &w.ThumbnailURL, &w.CPUCores,
		&w.MemoryMB, &w.ShmMB, &w.PidsLimit, &w.ProfileMode, &w.GPU, &w.GPUDevice, &w.ForceWayland, &w.Enabled,
		&settings, &w.CreatedAt, &w.UpdatedAt, &w.GroupIDs,
		&w.Kind, &w.LinkURL, &w.Hidden, &banner, &hooks, &form, &override, &w.Networks, &w.NetworkChoice,
		&w.Runtime, &w.DockerInDocker, &labels, &w.ProfileStorage)
	if err != nil {
		return nil, mapErr(err)
	}
	w.HostLabels = decodeStringMap(labels)
	_ = json.Unmarshal(banner, &w.Banner)
	_ = json.Unmarshal(hooks, &w.ExecHooks)
	_ = json.Unmarshal(form, &w.LaunchForm)
	_ = json.Unmarshal(override, &w.RunOverride)
	if w.LaunchForm == nil {
		w.LaunchForm = []LaunchField{}
	}
	if w.Networks == nil {
		w.Networks = []string{}
	}
	if w.Banner.Level == "" {
		w.Banner.Level = "info"
	}
	if len(progress) > 0 && string(progress) != "null" {
		var p PullProgress
		if json.Unmarshal(progress, &p) == nil {
			w.PullProgress = &p
		}
	}
	w.Settings = decodeValues(policy.ScopeWorkspace, settings)
	if w.Categories == nil {
		w.Categories = []string{}
	}
	return &w, nil
}

func (s *Store) ListWorkspaces(ctx context.Context) ([]*Workspace, error) {
	return s.queryWorkspaces(ctx, `select `+wsCols+` from workspaces w order by lower(w.name)`)
}

func (s *Store) queryWorkspaces(ctx context.Context, sql string, args ...any) ([]*Workspace, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Workspace{}
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) GetWorkspace(ctx context.Context, id string) (*Workspace, error) {
	return scanWorkspace(s.pool.QueryRow(ctx, `select `+wsCols+` from workspaces w where w.id=$1`, id))
}

// CatalogForUser lists enabled workspaces assigned to any group of userID.
func (s *Store) CatalogForUser(ctx context.Context, userID string) ([]*Workspace, error) {
	return s.queryWorkspaces(ctx, `select `+wsCols+` from workspaces w where w.enabled and not w.hidden and exists (
		select 1 from workspace_groups x join group_members m on m.group_id = x.group_id
		where x.workspace_id = w.id and m.user_id = $1) order by lower(w.name)`, userID)
}

// UserCanLaunch reports whether the workspace is enabled and assigned to one of the user's groups.
func (s *Store) UserCanLaunch(ctx context.Context, userID, workspaceID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `select exists(select 1 from workspaces w
		join workspace_groups x on x.workspace_id = w.id join group_members m on m.group_id = x.group_id
		where w.id=$1 and m.user_id=$2 and w.enabled)`, workspaceID, userID).Scan(&ok)
	return ok, mapErr(err)
}

// WorkspacePatch holds optional changes; nil fields are left alone.
type WorkspacePatch struct {
	Name           *string
	Description    *string
	Image          *string
	RegistryID     *string
	Family         *string
	Categories     *[]string
	ThumbnailURL   *string
	CPUCores       *float64
	MemoryMB       *int
	ShmMB          *int
	PidsLimit      *int
	ProfileMode    *string
	GPU            *string
	GPUDevice      *string
	ForceWayland   *bool
	Runtime        *string
	DockerInDocker *bool
	Enabled        *bool
	Settings       *policy.Values
	GroupIDs       *[]string
	Kind           *string
	LinkURL        *string
	Hidden         *bool
	Banner         *Banner
	ExecHooks      *ExecHooks
	LaunchForm     *[]LaunchField
	RunOverride    *RunOverride
	Networks       *[]string
	NetworkChoice  *string
	HostLabels     *map[string]string
	ProfileStorage *string
}

func (p *WorkspacePatch) apply(w *Workspace) {
	if p.Name != nil {
		w.Name = *p.Name
	}
	if p.Description != nil {
		w.Description = *p.Description
	}
	if p.Image != nil && *p.Image != w.Image {
		w.Image = *p.Image
		w.ImageDigest, w.RemoteDigest, w.ImageStatus, w.ImageError, w.PullProgress = nil, nil, "missing", nil, nil
	}
	if p.RegistryID != nil {
		w.RegistryID = p.RegistryID
	}
	if p.Family != nil {
		w.Family = *p.Family
	}
	if p.Categories != nil {
		w.Categories = *p.Categories
	}
	if p.ThumbnailURL != nil {
		w.ThumbnailURL = *p.ThumbnailURL
	}
	if p.CPUCores != nil {
		w.CPUCores = *p.CPUCores
	}
	if p.MemoryMB != nil {
		w.MemoryMB = *p.MemoryMB
	}
	if p.ShmMB != nil {
		w.ShmMB = *p.ShmMB
	}
	if p.PidsLimit != nil {
		w.PidsLimit = *p.PidsLimit
	}
	if p.ProfileMode != nil {
		w.ProfileMode = *p.ProfileMode
	}
	if p.Kind != nil {
		w.Kind = *p.Kind
	}
	if p.LinkURL != nil {
		w.LinkURL = *p.LinkURL
	}
	if p.Hidden != nil {
		w.Hidden = *p.Hidden
	}
	if p.Banner != nil {
		w.Banner = *p.Banner
	}
	if p.ExecHooks != nil {
		w.ExecHooks = *p.ExecHooks
	}
	if p.LaunchForm != nil {
		w.LaunchForm = *p.LaunchForm
	}
	if p.RunOverride != nil {
		w.RunOverride = *p.RunOverride
	}
	if p.Networks != nil {
		w.Networks = *p.Networks
	}
	if p.NetworkChoice != nil {
		w.NetworkChoice = *p.NetworkChoice
	}
	if p.GPU != nil {
		w.GPU = *p.GPU
	}
	if p.GPUDevice != nil {
		w.GPUDevice = *p.GPUDevice
	}
	if p.ForceWayland != nil {
		w.ForceWayland = *p.ForceWayland
	}
	if p.Runtime != nil {
		w.Runtime = *p.Runtime
	}
	if p.DockerInDocker != nil {
		w.DockerInDocker = *p.DockerInDocker
	}
	if p.Enabled != nil {
		w.Enabled = *p.Enabled
	}
	if p.Settings != nil {
		w.Settings = *p.Settings
	}
	if p.HostLabels != nil {
		w.HostLabels = *p.HostLabels
	}
	if p.ProfileStorage != nil {
		w.ProfileStorage = *p.ProfileStorage
	}
}

// NewWorkspaceDefaults are the defaults of a new workspace.
func NewWorkspaceDefaults() Workspace {
	return Workspace{Family: "custom", Categories: []string{}, CPUCores: 2, MemoryMB: 4096, ShmMB: 1024,
		PidsLimit: 4096, GPU: "none", Enabled: true, ImageStatus: "missing", Settings: policy.Values{},
		ProfileMode: ProfileOff, Kind: "container", Banner: Banner{Level: "info"}, LaunchForm: []LaunchField{},
		Networks: []string{}, NetworkChoice: "all", HostLabels: map[string]string{}, ProfileStorage: ProfileStorageHost}
}

func (s *Store) CreateWorkspace(ctx context.Context, p WorkspacePatch) (*Workspace, error) {
	w := NewWorkspaceDefaults()
	p.apply(&w)
	var id string
	err := s.tx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `insert into workspaces (name, description, image, registry_id, family, categories,
			thumbnail_url, cpu_cores, memory_mb, shm_mb, pids_limit, profile_mode, gpu, gpu_device, force_wayland,
			enabled, settings, kind, link_url, hidden, banner, exec_hooks, launch_form, run_override, networks, network_choice,
			runtime, docker_in_docker, host_labels, profile_storage)
			values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30)
			returning id`,
			w.Name, w.Description, w.Image, w.RegistryID, w.Family, w.Categories, w.ThumbnailURL, w.CPUCores,
			w.MemoryMB, w.ShmMB, w.PidsLimit, w.ProfileMode, w.GPU, w.GPUDevice, w.ForceWayland, w.Enabled,
			jsonb(w.Settings), w.Kind, w.LinkURL, w.Hidden, jsonb(w.Banner), jsonb(w.ExecHooks), jsonb(w.LaunchForm),
			jsonb(w.RunOverride), w.Networks, w.NetworkChoice, w.Runtime, w.DockerInDocker, jsonb(w.HostLabels),
			w.ProfileStorage).Scan(&id); err != nil {
			return err
		}
		if p.GroupIDs != nil {
			return setWorkspaceGroups(ctx, tx, id, *p.GroupIDs)
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetWorkspace(ctx, id)
}

// UpdateWorkspace applies p. imageChanged reports whether the image reference changed.
func (s *Store) UpdateWorkspace(ctx context.Context, id string, p WorkspacePatch) (ws *Workspace, imageChanged bool, err error) {
	err = s.tx(ctx, func(tx pgx.Tx) error {
		w, err := scanWorkspace(tx.QueryRow(ctx, `select `+wsCols+` from workspaces w where w.id=$1 for update`, id))
		if err != nil {
			return err
		}
		old := w.Image
		p.apply(w)
		imageChanged = old != w.Image
		var progress any
		if w.PullProgress != nil {
			progress = jsonb(w.PullProgress)
		}
		if _, err := tx.Exec(ctx, `update workspaces set name=$2, description=$3, image=$4, image_digest=$5, image_status=$6,
			image_error=$7, pull_progress=$8, remote_digest=$9, registry_id=$10, family=$11, categories=$12, thumbnail_url=$13,
			cpu_cores=$14, memory_mb=$15, shm_mb=$16, pids_limit=$17, profile_mode=$18, enabled=$19, settings=$20,
			gpu=$21, gpu_device=$22, force_wayland=$23, kind=$24, link_url=$25, hidden=$26, banner=$27, exec_hooks=$28,
			launch_form=$29, run_override=$30, networks=$31, network_choice=$32, runtime=$33, docker_in_docker=$34,
			host_labels=$35, profile_storage=$36, updated_at=now() where id=$1`,
			id, w.Name, w.Description, w.Image, w.ImageDigest, w.ImageStatus, w.ImageError, progress, w.RemoteDigest,
			w.RegistryID, w.Family, w.Categories, w.ThumbnailURL, w.CPUCores, w.MemoryMB, w.ShmMB, w.PidsLimit,
			w.ProfileMode, w.Enabled, jsonb(w.Settings), w.GPU, w.GPUDevice, w.ForceWayland, w.Kind, w.LinkURL, w.Hidden,
			jsonb(w.Banner), jsonb(w.ExecHooks), jsonb(w.LaunchForm), jsonb(w.RunOverride), w.Networks, w.NetworkChoice,
			w.Runtime, w.DockerInDocker, jsonb(w.HostLabels), w.ProfileStorage); err != nil {
			return err
		}
		if p.GroupIDs != nil {
			return setWorkspaceGroups(ctx, tx, id, *p.GroupIDs)
		}
		return nil
	})
	if err != nil {
		return nil, false, mapErr(err)
	}
	ws, err = s.GetWorkspace(ctx, id)
	return ws, imageChanged, err
}

func setWorkspaceGroups(ctx context.Context, tx pgx.Tx, id string, groupIDs []string) error {
	if _, err := tx.Exec(ctx, `delete from workspace_groups where workspace_id=$1`, id); err != nil {
		return err
	}
	for _, g := range groupIDs {
		if _, err := tx.Exec(ctx, `insert into workspace_groups (workspace_id, group_id) values ($1,$2) on conflict do nothing`, id, g); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeleteWorkspace(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from workspaces where id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetImageStatus records the pull state. progress may be nil.
func (s *Store) SetImageStatus(ctx context.Context, id, status string, imgErr *string, progress *PullProgress) error {
	var p any
	if progress != nil {
		p = jsonb(progress)
	}
	_, err := s.pool.Exec(ctx, `update workspaces set image_status=$2, image_error=$3, pull_progress=$4 where id=$1`,
		id, status, imgErr, p)
	return err
}

// SetImagePinned records a successful pull of image (guarding against a
// concurrent image change) and pins digest.
func (s *Store) SetImagePinned(ctx context.Context, id, image, digest string) error {
	_, err := s.pool.Exec(ctx, `update workspaces set image_status='ready', image_error=null, pull_progress=null,
		image_digest=$3, remote_digest=$3, update_checked_at=now() where id=$1 and image=$2`, id, image, digest)
	return err
}

func (s *Store) SetRemoteDigest(ctx context.Context, id, digest string) error {
	_, err := s.pool.Exec(ctx, `update workspaces set remote_digest=$2, update_checked_at=now() where id=$1`, id, digest)
	return err
}

// WorkspacesNeedingPull lists workspaces whose image is not ready (for the startup sweep).
func (s *Store) WorkspacesWithStatus(ctx context.Context, status string) ([]*Workspace, error) {
	return s.queryWorkspaces(ctx, `select `+wsCols+` from workspaces w where w.image_status=$1`, status)
}

// InstalledRegistryIDs maps registry id → workspace id.
func (s *Store) InstalledRegistryIDs(ctx context.Context) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `select registry_id, id from workspaces where registry_id is not null`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var r, id string
		if err := rows.Scan(&r, &id); err != nil {
			return nil, err
		}
		out[r] = id
	}
	return out, rows.Err()
}
