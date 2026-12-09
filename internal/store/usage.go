package store

import (
	"context"
	"sort"
	"time"
)

// syncUsage opens a usage span when a session is ready and closes it when it
// is not: running time counts only while ready (not paused, stopped or
// starting). Errors are ignored: accounting must never block the lifecycle.
func (s *Store) syncUsage(ctx context.Context, id string) {
	_, _ = s.pool.Exec(ctx, `update session_usage set ended_at=now() where session_id=$1 and ended_at is null
		and not exists (select 1 from sessions where id=$1 and state='ready')`, id)
	_, _ = s.pool.Exec(ctx, `insert into session_usage (session_id, user_id, workspace_id, workspace_name, image, started_at)
		select id, user_id, workspace_id, workspace_name, image, now() from sessions where id=$1 and state='ready'
		on conflict (session_id) where ended_at is null do nothing`, id)
}

// SyncAllUsage repairs spans after a restart: spans of sessions that are no
// longer ready are closed and ready sessions without a span get one.
func (s *Store) SyncAllUsage(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `update session_usage u set ended_at=greatest(u.started_at, coalesce(s.ended_at,
		s.paused_at, s.stopped_at, now())) from sessions s where s.id=u.session_id and u.ended_at is null and s.state <> 'ready'`); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `insert into session_usage (session_id, user_id, workspace_id, workspace_name, image, started_at)
		select id, user_id, workspace_id, workspace_name, image, coalesce(ready_at, now()) from sessions s where state='ready'
		and not exists (select 1 from session_usage u where u.session_id=s.id and u.ended_at is null)`)
	return err
}

// UsagePool selects whose running time counts: a user's own time (GroupID
// "") or that of every session launched in a group's shared pool.
type UsagePool struct {
	UserID  string
	GroupID string
}

// UsedSeconds returns the running time of pool since each of from, up to now.
func (s *Store) UsedSeconds(ctx context.Context, pool UsagePool, from []time.Time) ([]int64, error) {
	cond, arg := `u.user_id=$1`, pool.UserID
	if pool.GroupID != "" {
		cond, arg = `s.usage_pool=$1`, pool.GroupID
	}
	// A period with no spans gets one row of nulls from the left join; the
	// filter keeps it at 0 (greatest() would otherwise skip the null start).
	rows, err := s.pool.Query(ctx, `select f.i, coalesce(sum(extract(epoch from (coalesce(u.ended_at, now())
			- greatest(u.started_at, f.t)))) filter (where u.id is not null), 0)::bigint
		from unnest($2::timestamptz[]) with ordinality as f(t, i)
		left join (session_usage u join sessions s on s.id = u.session_id)
			on `+cond+` and coalesce(u.ended_at, now()) > f.t
		group by f.i order by f.i`, arg, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]int64, len(from))
	for rows.Next() {
		var i, secs int64
		if err := rows.Scan(&i, &secs); err != nil {
			return nil, err
		}
		if i >= 1 && int(i) <= len(out) {
			out[i-1] = max(secs, 0)
		}
	}
	return out, rows.Err()
}

// UsageRow is one line of a usage report.
type UsageRow struct {
	Key      string
	Label    string
	Seconds  int64
	Sessions int
	Users    int
}

// UsageReport sums running time within [from, to) grouped by user,
// workspace, image, group (current memberships; a user counts in each of
// their groups) or day (in loc).
func (s *Store) UsageReport(ctx context.Context, from, to time.Time, groupBy string, loc *time.Location) ([]UsageRow, error) {
	// overlap of each span with the period
	const spans = `select u.session_id, u.user_id, u.workspace_id, u.workspace_name, u.image,
			greatest(u.started_at, $1) as a, least(coalesce(u.ended_at, now()), $2) as b
		from session_usage u where u.started_at < $2 and coalesce(u.ended_at, now()) > $1`
	var q string
	args := []any{from, to}
	switch groupBy {
	case "workspace":
		q = `select coalesce(x.workspace_id::text, ''), max(x.workspace_name), sum(extract(epoch from b-a))::bigint,
			count(distinct x.session_id), count(distinct x.user_id) from (` + spans + `) x
			group by coalesce(x.workspace_id::text, ''), case when x.workspace_id is null then x.workspace_name else '' end`
	case "image":
		q = `select x.image, x.image, sum(extract(epoch from b-a))::bigint, count(distinct x.session_id),
			count(distinct x.user_id) from (` + spans + `) x group by x.image`
	case "group":
		q = `select coalesce(g.id::text, ''), coalesce(max(g.name), 'No group'), sum(extract(epoch from b-a))::bigint,
			count(distinct x.session_id), count(distinct x.user_id) from (` + spans + `) x
			left join group_members gm on gm.user_id = x.user_id left join groups g on g.id = gm.group_id
			group by g.id`
	case "day":
		q = `select to_char(d, 'YYYY-MM-DD'), to_char(d, 'YYYY-MM-DD'),
			sum(extract(epoch from (least(x.b, (d + interval '1 day') at time zone $3) - greatest(x.a, d at time zone $3))))::bigint,
			count(distinct x.session_id), count(distinct x.user_id)
			from (` + spans + `) x
			join generate_series(date_trunc('day', $1 at time zone $3), $2 at time zone $3, interval '1 day') d
			on x.a < (d + interval '1 day') at time zone $3 and x.b > d at time zone $3
			group by d`
		args = append(args, loc.String())
	default: // user
		q = `select x.user_id::text, coalesce(max(us.username), ''), sum(extract(epoch from b-a))::bigint,
			count(distinct x.session_id), 1 from (` + spans + `) x left join users us on us.id = x.user_id
			group by x.user_id`
	}
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageRow
	for rows.Next() {
		var r UsageRow
		if err := rows.Scan(&r.Key, &r.Label, &r.Seconds, &r.Sessions, &r.Users); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if groupBy == "day" {
			return out[i].Key < out[j].Key
		}
		return out[i].Seconds > out[j].Seconds
	})
	return out, nil
}

// Span is a running interval of a session.
type Span struct {
	Start, End time.Time
}

// UsageSpans returns the running intervals overlapping [from, to), clipped,
// at most limit of them.
func (s *Store) UsageSpans(ctx context.Context, from, to time.Time, limit int) ([]Span, error) {
	rows, err := s.pool.Query(ctx, `select greatest(started_at, $1), least(coalesce(ended_at, now()), $2)
		from session_usage where started_at < $2 and coalesce(ended_at, now()) > $1 order by started_at limit $3`,
		from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Span
	for rows.Next() {
		var sp Span
		if err := rows.Scan(&sp.Start, &sp.End); err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

// SessionCounts counts sessions by state (live ones only).
func (s *Store) SessionCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `select state, count(*) from sessions where state <> 'terminated' group by state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// CanSelectEgressGateway reports whether a user may pick a gateway at launch:
// it is enabled, user-selectable and assigned to one of the user's groups.
func (s *Store) CanSelectEgressGateway(ctx context.Context, userID, gatewayID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `select exists(select 1 from egress_gateways g
		join egress_gateway_groups gg on gg.gateway_id = g.id
		join group_members m on m.group_id = gg.group_id
		where g.id::text = $1 and m.user_id = $2 and g.enabled and g.user_selectable)`, gatewayID, userID).Scan(&ok)
	return ok, mapErr(err)
}

// EgressChoice is a gateway a user may pick at launch.
type EgressChoice struct {
	ID          string
	Name        string
	Description string
}

// UserEgressChoices lists the enabled, user-selectable gateways assigned to
// one of the user's groups.
func (s *Store) UserEgressChoices(ctx context.Context, userID string) ([]EgressChoice, error) {
	rows, err := s.pool.Query(ctx, `select distinct g.id::text, g.name, g.description from egress_gateways g
		join egress_gateway_groups gg on gg.gateway_id = g.id
		join group_members m on m.group_id = gg.group_id
		where m.user_id = $1 and g.enabled and g.user_selectable order by g.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EgressChoice{}
	for rows.Next() {
		var c EgressChoice
		if err := rows.Scan(&c.ID, &c.Name, &c.Description); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GatewayNameMap maps egress gateway ids to names.
func (s *Store) GatewayNameMap(ctx context.Context) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `select id::text, name from egress_gateways`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// PolicyRefExists reports whether a web filter (ref "web_filter") or egress
// gateway (ref "egress_gateway") exists.
func (s *Store) PolicyRefExists(ctx context.Context, ref, id string) (bool, error) {
	table := ""
	switch ref {
	case "web_filter":
		table = "web_filter_policies"
	case "egress_gateway":
		table = "egress_gateways"
	case "zone":
		table = "zones"
	default:
		return false, nil
	}
	var ok bool
	err := s.pool.QueryRow(ctx, `select exists(select 1 from `+table+` where id::text = $1)`, id).Scan(&ok)
	return ok, mapErr(err)
}
