package sessions

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/docker"
	"webtopui/internal/policy"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// CommitRequest saves a session's container as a new image.
type CommitRequest struct {
	Image            string // repo[:tag]
	Push             bool
	RegistryUser     string
	RegistryPassword string
	CreateWorkspace  bool
	WorkspaceName    string
	Actor            Actor
}

// ImageJob is the progress of a commit.
type ImageJob struct {
	ID          string
	SessionID   string
	Image       string
	State       string // running | done | failed
	Step        string
	Error       string
	StartedAt   time.Time
	FinishedAt  *time.Time
	ImageID     string
	WorkspaceID *string
}

// imageJobs keeps commit jobs in memory.
type imageJobs struct {
	mu   sync.Mutex
	jobs map[string]*ImageJob
}

func (j *imageJobs) get(id string) (ImageJob, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	x, ok := j.jobs[id]
	if !ok {
		return ImageJob{}, false
	}
	return *x, true
}

func (j *imageJobs) update(id string, fn func(*ImageJob)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if x, ok := j.jobs[id]; ok {
		fn(x)
	}
}

// ImageJob returns a commit job.
func (m *Manager) ImageJob(id string) (ImageJob, bool) { return m.jobs.get(id) }

// injectedPaths are files webtopUI writes into session containers; they are
// removed from committed images (shell globs).
var injectedPaths = []string{
	policy.WatermarkPath,
	RecordDir,
	"/etc/chromium/policies/managed/webtopui*",
	"/etc/opt/chrome/policies/managed/webtopui*",
	"/etc/brave/policies/managed/webtopui*",
	"/etc/opt/edge/policies/managed/webtopui*",
	"/etc/firefox/policies/policies.json",
	"/usr/lib/firefox/distribution/policies.json",
	"/usr/local/share/ca-certificates/webtopui*",
	"/custom-cont-init.d/*webtopui*",
}

// ValidImageRef checks a repo[:tag] reference for a commit.
func ValidImageRef(ref string) error {
	if ref == "" || len(ref) > 255 || strings.ContainsAny(ref, " \t\n@") {
		return errors.New("must be an image reference like registry.example.com/team/desktop:tag")
	}
	repo, tag := docker.SplitRef(ref)
	if repo == "" || repo != strings.ToLower(repo) {
		return errors.New("the repository must be lowercase")
	}
	if tag == "" {
		return errors.New("needs a tag")
	}
	return nil
}

// Commit starts saving a session's container as an image.
func (m *Manager) Commit(ctx context.Context, s *store.Session, req CommitRequest) (*ImageJob, error) {
	if s.State != store.StateReady && s.State != store.StateStopped {
		return nil, ErrWrongState
	}
	if deref(s.ContainerID) == "" {
		return nil, ErrWrongState
	}
	job := &ImageJob{ID: auth.RandomID(16), SessionID: s.ID, Image: req.Image, State: "running", Step: "committing",
		StartedAt: time.Now()}
	m.jobs.mu.Lock()
	for id, j := range m.jobs.jobs { // keep the map small
		if j.FinishedAt != nil && time.Since(*j.FinishedAt) > 24*time.Hour {
			delete(m.jobs.jobs, id)
		}
	}
	m.jobs.jobs[job.ID] = job
	cp := *job
	m.jobs.mu.Unlock()
	m.event(s.ID, "image.commit", req.Actor, map[string]any{"image": req.Image, "push": req.Push})
	m.goBackground(func() { m.runCommit(job.ID, s, req) })
	return &cp, nil
}

func (m *Manager) runCommit(jobID string, s *store.Session, req CommitRequest) {
	ctx, cancel := context.WithTimeout(m.ctx, 2*time.Hour)
	defer cancel()
	step := func(name string) { m.jobs.update(jobID, func(j *ImageJob) { j.Step = name }) }
	err := m.commit(ctx, jobID, s, req, step)
	now := time.Now()
	m.jobs.update(jobID, func(j *ImageJob) {
		j.FinishedAt = &now
		if err != nil {
			j.State, j.Error = "failed", err.Error()
		} else {
			j.State, j.Step = "done", "done"
		}
	})
	if err != nil {
		m.log.Warn("commit session", "session", s.ID, "image", req.Image, "err", err)
		m.event(s.ID, "image.commit_failed", System, map[string]any{"image": req.Image, "error": err.Error()})
		return
	}
	m.log.Info("session saved as image", "session", s.ID, "image", req.Image)
	m.event(s.ID, "image.committed", System, map[string]any{"image": req.Image})
}

func (m *Manager) commit(ctx context.Context, jobID string, s *store.Session, req CommitRequest, step func(string)) error {
	drv, err := m.sdriver(s)
	if err != nil {
		return err
	}
	dc := drv.Docker()
	cid := deref(s.ContainerID)
	src, err := dc.ImageInspect(ctx, s.Image)
	if err != nil {
		if src, err = dc.ImageInspect(ctx, strings.SplitN(s.Image, "@", 2)[0]); err != nil {
			return fmt.Errorf("source image: %w", err)
		}
	}
	cj, err := dc.ContainerInspect(ctx, cid)
	if err != nil {
		return err
	}
	cfg := cleanConfig(src, cj.Config.Env, cj.Config.Labels)
	repo, tag := docker.SplitRef(req.Image)

	// 1. Commit the session as it is (its env replaced by the image's).
	tmpRepo := "webtopui-commit-" + strings.ToLower(jobID)
	tmpImage, err := dc.ContainerCommit(ctx, cid, docker.CommitOptions{Repo: tmpRepo, Tag: "tmp", Pause: true,
		Config: &cfg, Comment: "webtopUI: session " + s.ID})
	if err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	defer func() { _ = dc.ImageRemove(context.WithoutCancel(ctx), tmpRepo+":tmp") }()

	// 2. Remove webtopUI's own files in a throwaway container, then commit that.
	step("cleaning")
	script := "rm -rf " + strings.Join(injectedPaths, " ") + "; (update-ca-certificates --fresh >/dev/null 2>&1 || true)"
	tc := docker.ContainerConfig{Image: tmpImage, User: "0", Labels: map[string]string{runtime.LabelManaged: "true",
		runtime.LabelKind: "commit"}}
	if len(src.Config.Entrypoint) > 0 {
		tc.Entrypoint = []string{"/bin/sh", "-c", script}
		tc.Cmd = src.Config.Cmd
	} else {
		tc.Entrypoint = []string{}
		tc.Cmd = []string{"/bin/sh", "-c", script}
	}
	tmpName := tmpRepo + "-clean"
	tid, err := dc.ContainerCreate(ctx, tmpName, tc, docker.HostConfig{NetworkMode: "none"}, "")
	if err != nil {
		return fmt.Errorf("cleanup container: %w", err)
	}
	defer func() { _ = dc.ContainerRemove(context.WithoutCancel(ctx), tid) }()
	if err := dc.ContainerStart(ctx, tid); err != nil {
		return fmt.Errorf("cleanup container: %w", err)
	}
	if code, err := dc.ContainerWait(ctx, tid); err != nil || code != 0 {
		return fmt.Errorf("cleanup failed (exit %d): %v", code, err)
	}
	final := cfg
	if len(src.Config.Entrypoint) == 0 && len(final.Cmd) == 0 {
		final.Cmd = []string{"/bin/sh"}
	}
	author := req.Actor.Name
	imageID, err := dc.ContainerCommit(ctx, tid, docker.CommitOptions{Repo: repo, Tag: tag, Config: &final,
		Author: author, Comment: "webtopUI: saved from session " + s.ID + " of " + s.Username})
	if err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	m.jobs.update(jobID, func(j *ImageJob) { j.ImageID = imageID })

	// 3. Push.
	if req.Push {
		step("pushing")
		host := registryHost(repo)
		var ra *docker.RegistryAuth
		if req.RegistryUser != "" || req.RegistryPassword != "" {
			ra = &docker.RegistryAuth{Username: req.RegistryUser, Password: req.RegistryPassword, ServerAddress: host}
		}
		if _, err := dc.ImagePush(ctx, repo, tag, ra, nil); err != nil {
			return fmt.Errorf("push: %w", err)
		}
	}

	// 4. A workspace that launches it.
	if req.CreateWorkspace {
		step("creating workspace")
		wsID, err := m.workspaceFromCommit(ctx, s, req, repo+":"+tag)
		if err != nil {
			return fmt.Errorf("workspace: %w", err)
		}
		m.jobs.update(jobID, func(j *ImageJob) { j.WorkspaceID = &wsID })
	}
	return nil
}

// cleanConfig is the image config of a committed session: the source
// image's command and environment. Variables webtopUI set on the session
// (credentials, tokens) are blanked, since Docker would otherwise copy the
// container's values into the image; webtopUI's labels are blanked too.
func cleanConfig(src *docker.Image, containerEnv []string, containerLabels map[string]string) docker.ContainerConfig {
	env := append([]string{}, src.Config.Env...)
	have := map[string]bool{}
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		have[k] = true
	}
	for _, e := range containerEnv {
		k, _, _ := strings.Cut(e, "=")
		if !have[k] {
			env = append(env, k+"=")
			have[k] = true
		}
	}
	labels := map[string]string{}
	for k, v := range src.Config.Labels {
		labels[k] = v
	}
	for k := range containerLabels {
		if _, ok := labels[k]; !ok {
			labels[k] = ""
		}
	}
	return docker.ContainerConfig{Env: env, Cmd: src.Config.Cmd, Entrypoint: src.Config.Entrypoint,
		User: src.Config.User, WorkingDir: src.Config.WorkingDir, ExposedPorts: src.Config.ExposedPorts, Labels: labels}
}

// registryHost is the registry of a repository ("" = Docker Hub).
func registryHost(repo string) string {
	first, _, ok := strings.Cut(repo, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return "https://index.docker.io/v1/"
}

// workspaceFromCommit copies the session's workspace to launch the new image.
func (m *Manager) workspaceFromCommit(ctx context.Context, s *store.Session, req CommitRequest, image string) (string, error) {
	name := strings.TrimSpace(req.WorkspaceName)
	if name == "" {
		name = s.WorkspaceName + " (saved " + time.Now().Format("2006-01-02") + ")"
	}
	desc := "Saved from session " + s.ID + " of " + s.Username + "."
	p := store.WorkspacePatch{Name: &name, Description: &desc, Image: &image}
	if s.WorkspaceID != nil {
		if src, err := m.st.GetWorkspace(ctx, *s.WorkspaceID); err == nil {
			p.Family, p.Categories, p.ThumbnailURL = &src.Family, &src.Categories, &src.ThumbnailURL
			p.CPUCores, p.MemoryMB, p.ShmMB, p.PidsLimit = &src.CPUCores, &src.MemoryMB, &src.ShmMB, &src.PidsLimit
			p.ProfileMode, p.GPU, p.GPUDevice, p.ForceWayland = &src.ProfileMode, &src.GPU, &src.GPUDevice, &src.ForceWayland
			p.Runtime, p.DockerInDocker, p.Settings = &src.Runtime, &src.DockerInDocker, &src.Settings
			p.Banner, p.ExecHooks, p.LaunchForm, p.RunOverride = &src.Banner, &src.ExecHooks, &src.LaunchForm, &src.RunOverride
			p.Networks, p.NetworkChoice, p.GroupIDs = &src.Networks, &src.NetworkChoice, &src.GroupIDs
		}
	}
	disabled := false
	p.Enabled = &disabled // an admin reviews and enables it
	ws, err := m.st.CreateWorkspace(ctx, p)
	if err != nil {
		return "", err
	}
	drv, err := m.sdriver(s)
	if err != nil {
		return ws.ID, err
	}
	digest, err := drv.LocalDigest(ctx, image)
	if err != nil {
		return ws.ID, err
	}
	if err := m.st.SetImagePinned(ctx, ws.ID, image, digest); err != nil {
		return ws.ID, err
	}
	return ws.ID, nil
}
