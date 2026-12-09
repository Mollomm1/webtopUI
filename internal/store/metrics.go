package store

import "context"

// Labeled is one value of a labeled metric.
type Labeled struct {
	Labels map[string]string
	Value  float64
}

// MetricsSnapshot are the database-backed values of /metrics.
type MetricsSnapshot struct {
	SessionsByState   map[string]int
	SessionsCreated   int64
	Users             int
	UsersDisabled     int
	Workspaces        int
	RecordingsByState map[string]int
	RecordingBytes    int64
	UsageSeconds      float64
	Gateways          []Labeled // name, kind, status → healthy 1/0
	Sinks             []Labeled // name, kind → sent total
	SinkErrors        []Labeled // name → 1 when the last attempt failed
}

// Metrics collects the snapshot (a handful of cheap aggregate queries).
func (s *Store) Metrics(ctx context.Context) (*MetricsSnapshot, error) {
	m := &MetricsSnapshot{SessionsByState: map[string]int{}, RecordingsByState: map[string]int{}}
	var err error
	if m.SessionsByState, err = s.SessionCounts(ctx); err != nil {
		return nil, err
	}
	if err := s.pool.QueryRow(ctx, `select (select count(*) from sessions),
		(select count(*) from users), (select count(*) from users where disabled),
		(select count(*) from workspaces),
		(select coalesce(sum(size_bytes), 0) from session_recordings where status='available'),
		(select coalesce(sum(extract(epoch from coalesce(ended_at, now()) - started_at)), 0) from session_usage)`).
		Scan(&m.SessionsCreated, &m.Users, &m.UsersDisabled, &m.Workspaces, &m.RecordingBytes, &m.UsageSeconds); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `select status, count(*) from session_recordings group by status`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			rows.Close()
			return nil, err
		}
		m.RecordingsByState[st] = n
	}
	rows.Close()
	rows, err = s.pool.Query(ctx, `select name, kind, status, enabled from egress_gateways order by name`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var name, kind, status string
		var enabled bool
		if err := rows.Scan(&name, &kind, &status, &enabled); err != nil {
			rows.Close()
			return nil, err
		}
		v := 0.0
		if status == "healthy" {
			v = 1
		}
		if enabled {
			m.Gateways = append(m.Gateways, Labeled{Labels: map[string]string{"gateway": name, "kind": kind}, Value: v})
		}
	}
	rows.Close()
	rows, err = s.pool.Query(ctx, `select name, kind, sent_total, enabled,
		(last_error_at is not null and (last_success_at is null or last_error_at > last_success_at)) from siem_sinks order by name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, kind string
		var sent int64
		var enabled, failing bool
		if err := rows.Scan(&name, &kind, &sent, &enabled, &failing); err != nil {
			return nil, err
		}
		if !enabled {
			continue
		}
		l := map[string]string{"sink": name, "kind": kind}
		m.Sinks = append(m.Sinks, Labeled{Labels: l, Value: float64(sent)})
		v := 0.0
		if failing {
			v = 1
		}
		m.SinkErrors = append(m.SinkErrors, Labeled{Labels: l, Value: v})
	}
	return m, rows.Err()
}
