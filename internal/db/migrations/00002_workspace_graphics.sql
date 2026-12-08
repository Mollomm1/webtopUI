-- +goose Up
-- GPU acceleration and display stack per workspace (ADR 0012).
alter table workspaces
    add column gpu           text    not null default 'none' check (gpu in ('none', 'dri', 'nvidia')),
    -- DRI: render node path; NVIDIA: GPU indexes or UUIDs, comma-separated. '' = default.
    add column gpu_device    text    not null default '',
    add column force_wayland boolean not null default false;

-- +goose Down
alter table workspaces
    drop column force_wayland,
    drop column gpu_device,
    drop column gpu;
