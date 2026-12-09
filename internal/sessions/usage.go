package sessions

import (
	"context"
	"fmt"
	"strings"
	"time"

	"webtopui/internal/policy"
	"webtopui/internal/store"
)

// Usage periods.
const (
	PeriodDay   = "day"
	PeriodWeek  = "week"
	PeriodMonth = "month"
	PeriodTotal = "total"
)

var usageKeys = []struct{ period, key string }{
	{PeriodDay, policy.UsageHoursDay}, {PeriodWeek, policy.UsageHoursWeek},
	{PeriodMonth, policy.UsageHoursMonth}, {PeriodTotal, policy.UsageHoursTotal},
}

// UsageLimit is one period's limit and use.
type UsageLimit struct {
	Period       string
	LimitSeconds int64 // 0 = no limit
	UsedSeconds  int64
	ResetsAt     *time.Time // start of the next period (nil for total)
}

// Remaining is the time left (-1 without a limit).
func (l UsageLimit) Remaining() int64 {
	if l.LimitSeconds == 0 {
		return -1
	}
	return max(l.LimitSeconds-l.UsedSeconds, 0)
}

// UsageStatus is a user's (or a group pool's) running time against limits.
type UsageStatus struct {
	Scope     string // user | group
	PoolID    string // group id for scope group
	PoolName  string
	Timezone  string
	Limits    []UsageLimit
	Exceeded  bool
	Exhausted string // the first exhausted period
}

// UsageLimitError refuses a launch or start when a limit is used up.
type UsageLimitError struct {
	Period   string
	Limit    time.Duration
	ResetsAt *time.Time
	Pool     string
}

func (e *UsageLimitError) Error() string {
	who := "your"
	if e.Pool != "" {
		who = "group " + e.Pool + "'s"
	}
	msg := fmt.Sprintf("%s %s usage limit of %s is used up", who, e.Period, fmtHours(e.Limit))
	if e.ResetsAt != nil {
		msg += "; it resets " + e.ResetsAt.Format("2006-01-02 15:04 MST")
	}
	return msg
}

func fmtHours(d time.Duration) string {
	h := d.Hours()
	if h == float64(int(h)) {
		if int(h) == 1 {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", int(h))
	}
	return fmt.Sprintf("%.1f hours", h)
}

// periodStarts returns the start of the current day, week (Monday), month and
// all time in loc, and the start of the next ones.
func periodStarts(now time.Time, loc *time.Location) (starts, next map[string]time.Time) {
	t := now.In(loc)
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	wd := (int(t.Weekday()) + 6) % 7 // Monday = 0
	week := day.AddDate(0, 0, -wd)
	month := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc)
	starts = map[string]time.Time{PeriodDay: day, PeriodWeek: week, PeriodMonth: month,
		PeriodTotal: time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)}
	next = map[string]time.Time{PeriodDay: day.AddDate(0, 0, 1), PeriodWeek: week.AddDate(0, 0, 7),
		PeriodMonth: month.AddDate(0, 1, 0)}
	return starts, next
}

// usagePool picks whose time counts for a resolved policy: the user's own,
// or the pool of the group whose settings set the limits (scope group).
func usagePool(r policy.Resolved, userID string, groups []policy.GroupValues) (store.UsagePool, string) {
	if r.String(policy.UsageLimitScope) != policy.UsageScopeGroup {
		return store.UsagePool{UserID: userID}, ""
	}
	for _, k := range usageKeys {
		if r.Int(k.key) == 0 {
			continue
		}
		name, ok := strings.CutPrefix(r.Source[k.key], "group:")
		if !ok {
			continue
		}
		for _, g := range groups {
			if g.Name == name && g.ID != "" {
				return store.UsagePool{UserID: userID, GroupID: g.ID}, g.Name
			}
		}
	}
	return store.UsagePool{UserID: userID}, ""
}

// usageStatus measures a pool against the limits of r.
func (m *Manager) usageStatus(ctx context.Context, r policy.Resolved, pool store.UsagePool, poolName string) (*UsageStatus, error) {
	loc := m.cfg.UsageLoc
	if loc == nil {
		loc = time.UTC
	}
	starts, next := periodStarts(time.Now(), loc)
	froms := make([]time.Time, len(usageKeys))
	for i, k := range usageKeys {
		froms[i] = starts[k.period]
	}
	used, err := m.st.UsedSeconds(ctx, pool, froms)
	if err != nil {
		return nil, err
	}
	st := &UsageStatus{Scope: policy.UsageScopeUser, Timezone: loc.String()}
	if pool.GroupID != "" {
		st.Scope, st.PoolID, st.PoolName = policy.UsageScopeGroup, pool.GroupID, poolName
	}
	for i, k := range usageKeys {
		l := UsageLimit{Period: k.period, LimitSeconds: int64(r.Int(k.key)) * 3600, UsedSeconds: used[i]}
		if n, ok := next[k.period]; ok {
			n := n
			l.ResetsAt = &n
		}
		if l.LimitSeconds > 0 && l.UsedSeconds >= l.LimitSeconds && !st.Exceeded {
			st.Exceeded, st.Exhausted = true, k.period
		}
		st.Limits = append(st.Limits, l)
	}
	return st, nil
}

// Usage returns a user's usage against the limits their groups and the
// system settings give them now.
func (m *Manager) Usage(ctx context.Context, userID string) (*UsageStatus, error) {
	sys, err := m.st.GetSystemSettings(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := m.st.UserGroupValues(ctx, userID)
	if err != nil {
		return nil, err
	}
	r := policy.Resolve(sys, groups, nil)
	pool, name := usagePool(r, userID, groups)
	return m.usageStatus(ctx, r, pool, name)
}

func (st *UsageStatus) limitError() error {
	if !st.Exceeded {
		return nil
	}
	for _, l := range st.Limits {
		if l.Period == st.Exhausted {
			return &UsageLimitError{Period: l.Period, Limit: time.Duration(l.LimitSeconds) * time.Second,
				ResetsAt: l.ResetsAt, Pool: st.PoolName}
		}
	}
	return nil
}

// checkSessionUsage refuses to (re)start a session whose pool is out of time.
func (m *Manager) checkSessionUsage(ctx context.Context, s *store.Session) error {
	st, err := newUsageResolver(m).status(ctx, s)
	if err != nil || st == nil {
		return nil // accounting must not block the lifecycle
	}
	return st.limitError()
}

// usageResolver measures sessions against the limits that apply to their
// user and workspace now, not the policy frozen at launch: a limit set or
// lowered later also covers running and stopped sessions. It caches the
// settings it reads, for one pass of the enforcer.
type usageResolver struct {
	m      *Manager
	sys    policy.Values
	sysErr error
	sysOK  bool
	groups map[string][]policy.GroupValues
	ws     map[string]policy.Values
	result map[string]*UsageStatus
}

func newUsageResolver(m *Manager) *usageResolver {
	return &usageResolver{m: m, groups: map[string][]policy.GroupValues{}, ws: map[string]policy.Values{},
		result: map[string]*UsageStatus{}}
}

// status is nil when no limit applies to the session.
func (u *usageResolver) status(ctx context.Context, s *store.Session) (*UsageStatus, error) {
	if !u.sysOK {
		u.sys, u.sysErr = u.m.st.GetSystemSettings(ctx)
		u.sysOK = true
	}
	if u.sysErr != nil {
		return nil, u.sysErr
	}
	groups, ok := u.groups[s.UserID]
	if !ok {
		g, err := u.m.st.UserGroupValues(ctx, s.UserID)
		if err != nil {
			return nil, err
		}
		groups, u.groups[s.UserID] = g, g
	}
	var wsv policy.Values
	if s.WorkspaceID != nil {
		v, ok := u.ws[*s.WorkspaceID]
		if !ok {
			if ws, err := u.m.st.GetWorkspace(ctx, *s.WorkspaceID); err == nil {
				v = ws.Settings
			}
			u.ws[*s.WorkspaceID] = v
		}
		wsv = v
	}
	r := policy.Resolve(u.sys, groups, wsv)
	limited := false
	for _, k := range usageKeys {
		if r.Int(k.key) > 0 {
			limited = true
		}
	}
	if !limited {
		return nil, nil
	}
	pool, name := usagePool(r, s.UserID, groups)
	key := pool.UserID + "|" + pool.GroupID + "|" + fmt.Sprint(r.Int(policy.UsageHoursDay), r.Int(policy.UsageHoursWeek),
		r.Int(policy.UsageHoursMonth), r.Int(policy.UsageHoursTotal))
	if st, ok := u.result[key]; ok {
		return st, nil
	}
	st, err := u.m.usageStatus(ctx, r, pool, name)
	if err != nil {
		return nil, err
	}
	u.result[key] = st
	return st, nil
}

// enforceUsage stops ready sessions whose user or group pool is over a limit.
func (m *Manager) enforceUsage(ctx context.Context) {
	ready, err := m.st.SessionsInStates(ctx, store.StateReady)
	if err != nil {
		return
	}
	u := newUsageResolver(m)
	for _, s := range ready {
		st, err := u.status(ctx, s)
		if err != nil || st == nil {
			continue
		}
		lerr := st.limitError()
		if lerr == nil {
			continue
		}
		m.log.Info("usage limit reached; stopping session", "session", s.ID, "user", s.Username, "limit", lerr)
		m.event(s.ID, "usage_limit", System, map[string]any{"error": lerr.Error()})
		if _, err := m.Stop(ctx, s.ID, System, "usage_limit"); err != nil {
			m.log.Warn("stop session at usage limit", "session", s.ID, "err", err)
		}
	}
}
