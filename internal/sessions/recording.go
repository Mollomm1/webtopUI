package sessions

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"webtopui/internal/policy"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// RecordDir is where Selkies writes recordings inside a session container.
const RecordDir = "/var/lib/webtopui/recordings"

// recordingCheckEvery is how often the watchdog checks running recorders.
const recordingCheckEvery = 30 * time.Second

// recState is a session's current recording segment.
type recState struct {
	rec     *store.Recording
	started time.Time
}

// cuToken is the per-session bearer token of the Selkies computer-use API
// (recording and screenshots). Only the manager uses it; the gateway refuses
// those endpoints to browsers.
func (m *Manager) cuToken(sessionID string) string {
	return m.keys.Sign("computer-use", sessionID)
}

// recordingFiles creates the recording directory (owned by the desktop user)
// in a new container.
func recordingFiles() []runtime.File {
	return []runtime.File{{Path: RecordDir + "/.keep", Content: nil, Mode: 0o600, UID: runtime.DesktopUID,
		GID: runtime.DesktopUID}}
}

// cuStatus is the answer of /record_start, /record_stop and /record_status.
type cuStatus struct {
	Active    bool    `json:"active"`
	Stopped   bool    `json:"stopped"`
	Frames    int64   `json:"frames"`
	DurationS float64 `json:"duration_s"`
	Bytes     int64   `json:"bytes"`
	Path      string  `json:"path"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	Error     string  `json:"error"`
}

// cuCall calls the Selkies computer-use API of a ready session.
func (m *Manager) cuCall(ctx context.Context, s *store.Session, method, path string, body, out any) error {
	ip := deref(s.ContainerIP)
	if ip == "" {
		return errors.New("session has no address")
	}
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = b
	}
	// In path routing Selkies may serve its API under SUBFOLDER; try the
	// session's base path first, then the root.
	bases := []string{"/"}
	if bp := m.basePath(s.ID); bp != "/" {
		bases = []string{bp, "/"}
	}
	hc, err := m.httpClient(s, 60*time.Second)
	if err != nil {
		return err
	}
	var last error
	for _, base := range bases {
		u := "http://" + runtime.Target(ip) + strings.TrimSuffix(base, "/") + path
		req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+m.cuToken(s.ID))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := hc.Do(req)
		if err != nil {
			return err
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound && len(bases) > 1 && base != "/" {
			last = fmt.Errorf("%s %s: %s", method, path, resp.Status)
			continue
		}
		if resp.StatusCode >= 300 {
			msg := strings.TrimSpace(string(b))
			if len(msg) > 300 {
				msg = msg[:300]
			}
			return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, msg)
		}
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				return fmt.Errorf("%s %s: bad answer: %w", method, path, err)
			}
		}
		return nil
	}
	return last
}

// startRecording starts a new segment. Launches of recorded sessions fail
// when it fails.
func (m *Manager) startRecording(ctx context.Context, s *store.Session) error {
	if m.recs == nil {
		return errors.New("recording storage is not configured")
	}
	set, err := m.recs.Settings(ctx)
	if err != nil {
		return err
	}
	// Segments left open by a manager restart or a failed stop: their files
	// are still in the container, so save them before starting a new one.
	if prev, err := m.st.SessionRecordings(ctx, s.ID); err == nil {
		for _, r := range prev {
			if r.Status == store.RecRecording {
				m.finishSegment(ctx, s, &recState{rec: r, started: r.StartedAt}, cuStatus{}, "recovered")
			}
		}
	}
	uid := s.UserID
	rec := &store.Recording{SessionID: s.ID, UserID: &uid, Username: s.Username, WorkspaceName: s.WorkspaceName,
		Storage: set.Backend}
	if err := m.st.CreateRecording(ctx, rec); err != nil {
		return err
	}
	var st cuStatus
	err = m.cuCall(ctx, s, http.MethodPost, "/record_start", map[string]any{"path": rec.ID + ".mp4", "fps": set.FPS}, &st)
	if err == nil && st.Error != "" {
		err = errors.New(st.Error)
	}
	if err != nil {
		_ = m.st.RecordingFailed(context.WithoutCancel(ctx), rec.ID, "could not start: "+err.Error())
		return fmt.Errorf("start recording: %w", err)
	}
	m.event(s.ID, "recording.started", System, map[string]any{"recording_id": rec.ID, "seq": rec.Seq})
	return nil
}

// stopRecording ends the current segment and copies its file out of the
// container (which must still exist); storing it continues in the
// background. Safe to call when nothing is recording.
func (m *Manager) stopRecording(ctx context.Context, s *store.Session, reason string) {
	rs := m.openRecording(ctx, s.ID)
	if rs == nil {
		return
	}
	var st cuStatus
	if err := m.cuCall(ctx, s, http.MethodPost, "/record_stop", nil, &st); err != nil {
		m.log.Warn("stop recording", "session", s.ID, "err", err)
	}
	m.finishSegment(ctx, s, rs, st, reason)
}

// finishSegment records stats, spools the file out of the container and
// hands it to storage.
func (m *Manager) finishSegment(ctx context.Context, s *store.Session, rs *recState, st cuStatus, reason string) {
	now := time.Now()
	stats := store.RecordingStats{EndedAt: now, DurationMS: int64(st.DurationS * 1000), Frames: st.Frames,
		SizeBytes: st.Bytes, Width: st.Width, Height: st.Height}
	if stats.DurationMS == 0 {
		stats.DurationMS = now.Sub(rs.started).Milliseconds()
	}
	if err := m.st.FinishRecording(ctx, rs.rec.ID, stats); err != nil {
		m.log.Warn("finish recording", "recording", rs.rec.ID, "err", err)
	}
	m.event(s.ID, "recording.stopped", System, map[string]any{"recording_id": rs.rec.ID, "seq": rs.rec.Seq,
		"reason": reason, "duration_ms": stats.DurationMS})
	spooled, size, err := m.spool(ctx, s, rs.rec.ID)
	if err != nil {
		msg := "could not copy the video out of the session: " + err.Error()
		m.log.Warn("recording lost", "session", s.ID, "recording", rs.rec.ID, "err", err)
		_ = m.st.RecordingFailed(context.WithoutCancel(ctx), rs.rec.ID, msg)
		m.event(s.ID, "recording.failed", System, map[string]any{"recording_id": rs.rec.ID, "error": msg})
		return
	}
	// Free the session's disk (best effort; the container may be going away).
	if cid := deref(s.ContainerID); cid != "" && reason != "terminated" {
		if drv, err := m.sdriver(s); err == nil {
			rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, _ = drv.Exec(rctx, cid, "rm -f "+RecordDir+"/"+rs.rec.ID+".mp4", "", nil, 1024)
			cancel()
		}
	}
	rec := *rs.rec
	retention := policy.FromValues(s.ResolvedPolicy).Int(policy.RecordingRetention)
	m.goBackground(func() { m.storeSegment(&rec, spooled, size, retention) })
}

// spoolDir holds segments copied out of containers until they are stored.
func (m *Manager) spoolDir() string { return filepath.Join(m.cfg.DataDir, "recordings-spool") }

// spool copies a segment out of a container (running, paused or stopped)
// into the spool directory.
func (m *Manager) spool(ctx context.Context, s *store.Session, recID string) (string, int64, error) {
	containerID := deref(s.ContainerID)
	if containerID == "" {
		return "", 0, errors.New("no container")
	}
	drv, err := m.sdriver(s)
	if err != nil {
		return "", 0, err
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	rc, err := drv.Docker().CopyFromContainer(cctx, containerID, RecordDir+"/"+recID+".mp4")
	if err != nil {
		return "", 0, err
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	hdr, err := tr.Next()
	if err != nil {
		return "", 0, fmt.Errorf("read archive: %w", err)
	}
	if hdr.Typeflag != tar.TypeReg {
		return "", 0, errors.New("recording is not a regular file")
	}
	if err := os.MkdirAll(m.spoolDir(), 0o700); err != nil {
		return "", 0, err
	}
	p := filepath.Join(m.spoolDir(), recID+".mp4")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, err
	}
	n, err := io.Copy(f, tr)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(p)
		return "", 0, err
	}
	return p, n, nil
}

// storeSegment moves a spooled segment to storage, retrying for a while.
func (m *Manager) storeSegment(rec *store.Recording, spooled string, size int64, retentionDays int) {
	var err error
	for attempt := 0; attempt < 6; attempt++ {
		if attempt > 0 {
			select {
			case <-m.ctx.Done():
				return // retried at the next start
			case <-time.After(time.Duration(1<<attempt) * 5 * time.Second):
			}
		}
		err = m.storeOnce(rec, spooled, size, retentionDays)
		if err == nil {
			return
		}
		m.log.Warn("store recording; will retry", "recording", rec.ID, "attempt", attempt+1, "err", err)
	}
	_ = m.st.RecordingFailed(context.Background(), rec.ID, "could not store the video: "+err.Error())
	m.event(rec.SessionID, "recording.failed", System, map[string]any{"recording_id": rec.ID, "error": err.Error()})
	// The spooled file stays for an administrator to recover.
}

func (m *Manager) storeOnce(rec *store.Recording, spooled string, size int64, retentionDays int) error {
	ctx, cancel := context.WithTimeout(m.ctx, 30*time.Minute)
	defer cancel()
	f, err := os.Open(spooled)
	if err != nil {
		return err
	}
	defer f.Close()
	backend, key, err := m.recs.Put(ctx, rec, f, size)
	if err != nil {
		return err
	}
	var exp *time.Time
	if retentionDays > 0 {
		t := time.Now().Add(time.Duration(retentionDays) * 24 * time.Hour)
		exp = &t
	}
	if err := m.st.RecordingStored(ctx, rec.ID, backend, key, size, exp); err != nil {
		return err
	}
	f.Close()
	_ = os.Remove(spooled)
	m.log.Info("recording stored", "session", rec.SessionID, "recording", rec.ID, "backend", backend, "key", key,
		"bytes", size)
	return nil
}

// watchRecordings keeps recorders running and cuts segments: a recorder
// found stopped (killed, crashed, or stopped from inside the desktop) is
// logged and restarted.
func (m *Manager) watchRecordings(ctx context.Context) {
	ready, err := m.st.SessionsInStates(ctx, store.StateReady)
	if err != nil {
		return
	}
	set, err := m.recs.Settings(ctx)
	if err != nil {
		return
	}
	for _, s := range ready {
		if !s.Recording || !m.claim(s.ID) {
			continue
		}
		func() {
			defer m.release(s.ID)
			m.checkRecorder(ctx, s, time.Duration(set.SegmentMinutes)*time.Minute)
		}()
	}
}

// openRecording is a session's segment being recorded (nil = none). The
// database, not replica memory, says which one it is, so any manager
// replica can cut, stop or adopt it.
func (m *Manager) openRecording(ctx context.Context, sessionID string) *recState {
	recs, err := m.st.SessionRecordings(ctx, sessionID)
	if err != nil {
		return nil
	}
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i].Status == store.RecRecording {
			return &recState{rec: recs[i], started: recs[i].StartedAt}
		}
	}
	return nil
}

func (m *Manager) checkRecorder(ctx context.Context, s *store.Session, segment time.Duration) {
	rs := m.openRecording(ctx, s.ID)
	var st cuStatus
	if err := m.cuCall(ctx, s, http.MethodGet, "/record_status", nil, &st); err != nil {
		m.log.Warn("recording status", "session", s.ID, "err", err)
		return
	}
	if rs != nil && st.Active && st.Path != "" && m.openSegment(ctx, s.ID, st.Path) == nil {
		// The recorder writes a file no open segment row knows: start over.
		rs = nil
	}
	if rs == nil {
		if st.Active {
			_ = m.cuCall(ctx, s, http.MethodPost, "/record_stop", nil, nil)
		}
		if err := m.startRecording(ctx, s); err != nil {
			m.recorderDown(ctx, s, err)
		}
		return
	}
	if !st.Active {
		m.event(s.ID, "recording.interrupted", System, map[string]any{"recording_id": rs.rec.ID, "error": st.Error})
		_ = m.st.Audit(ctx, store.AuditEntry{ActorName: System.Name, Action: "recording.interrupted",
			Target: s.ID, Data: map[string]any{"recording_id": rs.rec.ID, "user": s.Username}})
		m.finishSegment(ctx, s, rs, st, "interrupted")
		if err := m.startRecording(ctx, s); err != nil {
			m.recorderDown(ctx, s, err)
		}
		return
	}
	if time.Since(rs.started) >= segment {
		m.stopRecording(ctx, s, "segment")
		if err := m.startRecording(ctx, s); err != nil {
			m.recorderDown(ctx, s, err)
		}
	}
}

// recorderDown handles a recorded session whose recorder cannot run: it is
// paused (fail closed) so it does not keep running unrecorded.
func (m *Manager) recorderDown(ctx context.Context, s *store.Session, err error) {
	m.log.Warn("recording cannot run; pausing the session", "session", s.ID, "err", err)
	m.event(s.ID, "recording.failed", System, map[string]any{"error": err.Error()})
	m.release(s.ID) // Pause claims the session itself
	defer m.claim(s.ID)
	if _, perr := m.Pause(ctx, s.ID, System, "recording_failed"); perr != nil {
		m.log.Warn("pause unrecorded session", "session", s.ID, "err", perr)
	}
}

// openSegment finds the open recording row of a file Selkies reports.
func (m *Manager) openSegment(ctx context.Context, sessionID, path string) *store.Recording {
	id := strings.TrimSuffix(filepath.Base(path), ".mp4")
	rec, err := m.st.GetRecording(ctx, id)
	if err != nil || rec.SessionID != sessionID || rec.Status != store.RecRecording {
		return nil
	}
	return rec
}

// recoverRecordings runs at start: segments spooled but not stored are
// stored again; segments of sessions that are gone are marked failed.
func (m *Manager) recoverRecordings(ctx context.Context) {
	if m.recs == nil {
		return
	}
	open, err := m.st.OpenRecordings(ctx)
	if err != nil {
		return
	}
	for _, rec := range open {
		spooled := filepath.Join(m.spoolDir(), rec.ID+".mp4")
		if fi, err := os.Stat(spooled); err == nil && rec.Status == store.RecProcessing {
			s, _ := m.st.GetSession(ctx, rec.SessionID)
			days := 0
			if s != nil {
				days = policy.FromValues(s.ResolvedPolicy).Int(policy.RecordingRetention)
			}
			m.goBackground(func() { m.storeSegment(rec, spooled, fi.Size(), days) })
			continue
		}
		if rec.Status == store.RecProcessing && m.cl != nil && time.Since(rec.StartedAt) < 24*time.Hour {
			continue // another replica may be storing it from its spool
		}
		s, err := m.st.GetSession(ctx, rec.SessionID)
		if err == nil && rec.Status == store.RecRecording && (s.State == store.StateReady || s.State == store.StatePaused) {
			continue // the watchdog adopts it, or finishes it on stop
		}
		if err == nil && rec.Status == store.RecRecording && deref(s.ContainerID) != "" && s.State != store.StateTerminated {
			// Stopped or stopping session: the file is still in the container.
			rs := &recState{rec: rec, started: rec.StartedAt}
			m.finishSegment(ctx, s, rs, cuStatus{}, "recovered")
			continue
		}
		_ = m.st.RecordingFailed(ctx, rec.ID, "the manager stopped before this segment was saved")
	}
}

// expireRecordings deletes videos past their retention.
func (m *Manager) expireRecordings(ctx context.Context) {
	if m.recs == nil {
		return
	}
	expired, err := m.st.ExpiredRecordings(ctx, time.Now(), 200)
	if err != nil {
		return
	}
	for _, rec := range expired {
		if err := m.recs.Delete(ctx, rec); err != nil {
			m.log.Warn("delete expired recording", "recording", rec.ID, "err", err)
			continue
		}
		_ = m.st.MarkRecordingDeleted(ctx, rec.ID)
		_ = m.st.Audit(ctx, store.AuditEntry{ActorName: System.Name, Action: "recording.delete", Target: rec.ID,
			Data: map[string]any{"session_id": rec.SessionID, "user": rec.Username, "reason": "retention"}})
	}
}
