package sessions

import (
	"context"
	"strings"
	"time"

	"webtopui/internal/store"
)

const defaultHookTimeout = 60 * time.Second

func hookEnv(s *store.Session, u *store.User) []string {
	env := []string{"WEBTOPUI_SESSION_ID=" + s.ID, "WEBTOPUI_USER=" + s.Username, "WEBTOPUI_USER_ID=" + s.UserID,
		"WEBTOPUI_WORKSPACE_ID=" + deref(s.WorkspaceID)}
	if u != nil {
		env = append(env, "WEBTOPUI_USER_EMAIL="+u.Email)
	}
	for k, v := range s.LaunchValues {
		env = append(env, "WEBTOPUI_LAUNCH_"+strings.ToUpper(k)+"="+v)
	}
	return env
}

// runHook runs one exec hook and records the outcome on the timeline.
func (m *Manager) runHook(ctx context.Context, s *store.Session, u *store.User, name string, h *store.Hook) {
	if h == nil || strings.TrimSpace(h.Command) == "" || s.ContainerID == nil {
		return
	}
	timeout := time.Duration(h.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = defaultHookTimeout
	}
	hctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	drv, err := m.sdriver(s)
	if err != nil {
		m.event(s.ID, "hook."+name, System, map[string]any{"hook": name, "error": err.Error()})
		return
	}
	res, err := drv.Exec(hctx, *s.ContainerID, h.Command, h.User, hookEnv(s, u), 4<<10)
	data := map[string]any{"hook": name, "took_ms": time.Since(start).Milliseconds()}
	if err != nil {
		data["error"] = err.Error()
		m.log.Warn("exec hook failed", "session", s.ID, "hook", name, "err", err)
	} else {
		data["exit_code"] = res.ExitCode
		if res.ExitCode != 0 {
			data["output"] = string(res.Output)
			m.log.Warn("exec hook exited non-zero", "session", s.ID, "hook", name, "code", res.ExitCode)
		}
	}
	m.event(s.ID, "hook."+name, System, data)
}

// runLaunchHooks runs first_launch then assign before the session is
// marked ready, so the desktop is set up when the user first sees it.
func (m *Manager) runLaunchHooks(ctx context.Context, s *store.Session, ws *store.Workspace, u *store.User) {
	if s.HooksDone {
		return
	}
	m.runHook(ctx, s, u, "first_launch", ws.ExecHooks.FirstLaunch)
	m.runHook(ctx, s, u, "assign", ws.ExecHooks.Assign)
	_ = m.st.MarkHooksDone(ctx, s.ID)
}

// OnConnect runs the workspace's go hook when the owner (re)connects.
func (m *Manager) OnConnect(s *store.Session) {
	if s.WorkspaceID == nil {
		return
	}
	m.goBackground(func() {
		ctx, cancel := context.WithTimeout(m.ctx, 10*time.Minute)
		defer cancel()
		ws, err := m.st.GetWorkspace(ctx, *s.WorkspaceID)
		if err != nil || ws.ExecHooks.Go == nil {
			return
		}
		u, _ := m.st.GetUser(ctx, s.UserID)
		m.runHook(ctx, s, u, "go", ws.ExecHooks.Go)
	})
}
