package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/policy"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// Sharing errors.
var (
	ErrNotSecure      = errors.New("this session was started before sharing existed; start a new one to share it")
	ErrSharingOff     = errors.New("sharing is not allowed for this session")
	ErrControlDenied  = errors.New("only view-only sharing is allowed for this session")
	ErrLinksDenied    = errors.New("share links are not allowed for this session")
	ErrGuestDenied    = errors.New("links without sign-in are not allowed for this session")
	ErrShareSelf      = errors.New("you cannot share a session with yourself")
	ErrShareNoTarget  = errors.New("choose a user or create a link")
	ErrShareNotActive = errors.New("share not found, revoked or expired")
)

// ShadowTTL is how long an admin shadow lasts unless ended earlier.
const ShadowTTL = 4 * time.Hour

// tokenEntry is one row of Selkies' token table (secure mode).
type tokenEntry struct {
	Role      string `json:"role"`
	Slot      *int   `json:"slot"`
	MKControl bool   `json:"mk_control,omitempty"`
}

// OwnerToken returns the owner's Selkies token ("" for pre-Phase-2 sessions).
func (m *Manager) OwnerToken(s *store.Session) (string, error) {
	if s.OwnerTokenEnc == nil {
		return "", nil
	}
	b, err := m.keys.Open(s.OwnerTokenEnc, []byte("owner:"+s.ID))
	return string(b), err
}

// ParticipantToken returns a participant's Selkies token.
func (m *Manager) ParticipantToken(p *store.Participant) (string, error) {
	b, err := m.keys.Open(p.TokenEnc, []byte("participant:"+p.SessionID))
	return string(b), err
}

// tokenTable builds the Selkies token table of a session: the owner as a
// controller and every active participant. A "take over" shadow gets
// keyboard and mouse exclusively (Selkies mk_control); everyone else is then
// read-only until it ends.
func (m *Manager) tokenTable(ctx context.Context, s *store.Session) (map[string]tokenEntry, error) {
	owner, err := m.OwnerToken(s)
	if err != nil {
		return nil, err
	}
	table := map[string]tokenEntry{owner: {Role: "controller"}}
	ps, err := m.st.SessionParticipants(ctx, s.ID, false)
	if err != nil {
		return nil, err
	}
	var takeover string
	for _, p := range ps {
		tok, err := m.ParticipantToken(p)
		if err != nil {
			return nil, err
		}
		role := "viewer"
		if p.Mode == policy.SharingControl {
			role = "controller"
			if p.Kind == store.ParticipantShadow {
				takeover = tok // the latest takeover wins
			}
		}
		table[tok] = tokenEntry{Role: role}
	}
	if takeover != "" {
		e := table[takeover]
		e.MKControl = true
		table[takeover] = e
	}
	return table, nil
}

// provision sends the session's token table to Selkies (after start, and
// whenever participants change). No stream flows before the first table.
func (m *Manager) provision(ctx context.Context, s *store.Session) error {
	if !s.Secure() {
		return nil
	}
	if s.ContainerIP == nil || *s.ContainerIP == "" {
		return errors.New("session has no address")
	}
	table, err := m.tokenTable(ctx, s)
	if err != nil {
		return err
	}
	master, err := m.keys.Open(s.MasterTokenEnc, []byte("master:"+s.ID))
	if err != nil {
		return err
	}
	basic, err := m.authHeader(s)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(table)
	hc, err := m.httpClient(s, 5*time.Second)
	if err != nil {
		return err
	}
	url := "http://" + runtime.Target(*s.ContainerIP) + m.basePath(s.ID) + "api/tokens"
	var last error
	for attempt := 0; attempt < 10; attempt++ {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", basic)
		req.Header.Set("Selkies-Authorization", "Bearer "+string(master))
		resp, err := hc.Do(req)
		if err == nil {
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			err = fmt.Errorf("selkies answered %d: %s", resp.StatusCode, bytes.TrimSpace(msg))
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return err
			}
		}
		last = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return last
}

// reprovision re-sends the token table of a ready session (background use).
func (m *Manager) reprovision(id string) {
	ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
	defer cancel()
	s, err := m.st.GetSession(ctx, id)
	if err != nil || s.State != store.StateReady {
		return // stopped/paused sessions get theirs when they start
	}
	if err := m.provision(ctx, s); err != nil {
		m.log.Warn("update session tokens", "session", id, "err", err)
	}
}

// ShareRequest is an owner's (or admin's) request to share a session.
type ShareRequest struct {
	Mode         string // view | control
	UserID       string // share with this user ...
	Link         bool   // ... or create a link
	RequireLogin bool
	ExpiresIn    time.Duration // 0 = the policy maximum
	Label        string
	Actor        Actor
}

// CreateShare adds a participant within the session's sharing policy. For
// link shares it also returns the link secret (shown once).
func (m *Manager) CreateShare(ctx context.Context, s *store.Session, req ShareRequest) (*store.Participant, string, error) {
	if !s.Secure() {
		return nil, "", ErrNotSecure
	}
	r := policy.FromValues(s.ResolvedPolicy)
	switch r.String(policy.Sharing) {
	case policy.SharingOff:
		return nil, "", ErrSharingOff
	case policy.SharingView:
		if req.Mode == policy.SharingControl {
			return nil, "", ErrControlDenied
		}
	}
	if req.Link && !r.Bool(policy.SharingLinks) {
		return nil, "", ErrLinksDenied
	}
	if req.Link && !req.RequireLogin && !r.Bool(policy.SharingGuestLinks) {
		return nil, "", ErrGuestDenied
	}
	if !req.Link && req.UserID == "" {
		return nil, "", ErrShareNoTarget
	}
	if !req.Link && req.UserID == s.UserID {
		return nil, "", ErrShareSelf
	}
	max := time.Duration(r.Int(policy.SharingMaxLife)) * time.Second
	ttl := req.ExpiresIn
	if ttl <= 0 || ttl > max {
		ttl = max
	}
	exp := time.Now().Add(ttl)
	p := &store.Participant{SessionID: s.ID, Mode: req.Mode, RequireLogin: true, Label: req.Label, ExpiresAt: &exp,
		CreatedByName: req.Actor.Name}
	if req.Actor.ID != "" {
		p.CreatedByID = &req.Actor.ID
	}
	var link string
	var linkHash []byte
	if req.Link {
		p.Kind = store.ParticipantLink
		p.RequireLogin = req.RequireLogin
		link = auth.RandomToken(32)
		linkHash = auth.HashToken(link)
	} else {
		p.Kind = store.ParticipantUser
		uid := req.UserID
		p.UserID = &uid
	}
	if err := m.addParticipant(ctx, s, p, linkHash); err != nil {
		return nil, "", err
	}
	data := map[string]any{"share_id": p.ID, "kind": p.Kind, "mode": p.Mode, "expires_at": exp}
	if p.UserID != nil {
		data["user_id"] = *p.UserID
	}
	m.event(s.ID, "share.created", req.Actor, data)
	return p, link, nil
}

// Shadow gives an admin a viewer token, or with control the keyboard and
// mouse (take over), for ShadowTTL.
func (m *Manager) Shadow(ctx context.Context, s *store.Session, mode, reason string, a Actor) (*store.Participant, error) {
	if !s.Secure() {
		return nil, ErrNotSecure
	}
	exp := time.Now().Add(ShadowTTL)
	p := &store.Participant{SessionID: s.ID, Kind: store.ParticipantShadow, Mode: mode, RequireLogin: true,
		Label: reason, ExpiresAt: &exp, CreatedByName: a.Name}
	if a.ID != "" {
		p.CreatedByID, p.UserID = &a.ID, &a.ID
	}
	if err := m.addParticipant(ctx, s, p, nil); err != nil {
		return nil, err
	}
	m.event(s.ID, "shadow.started", a, map[string]any{"participant_id": p.ID, "mode": mode, "reason": reason})
	return p, nil
}

func (m *Manager) addParticipant(ctx context.Context, s *store.Session, p *store.Participant, linkHash []byte) error {
	tok := auth.RandomToken(32)
	p.TokenEnc = m.keys.Seal([]byte(tok), []byte("participant:"+s.ID))
	if err := m.st.CreateParticipant(ctx, p, linkHash); err != nil {
		return err
	}
	if s.State == store.StateReady {
		if err := m.provision(ctx, s); err != nil {
			_, _ = m.st.RevokeParticipant(context.WithoutCancel(ctx), s.ID, p.ID)
			return fmt.Errorf("update desktop tokens: %w", err)
		}
	}
	return nil
}

// RevokeParticipant ends a share or shadow at once: Selkies drops its token
// (closing its stream with "token revoked") and the gateway refuses it.
func (m *Manager) RevokeParticipant(ctx context.Context, s *store.Session, pid string, a Actor) error {
	p, err := m.st.GetParticipant(ctx, pid)
	if err != nil || p.SessionID != s.ID {
		return ErrShareNotActive
	}
	ok, err := m.st.RevokeParticipant(ctx, s.ID, pid)
	if err != nil {
		return err
	}
	if !ok {
		return ErrShareNotActive
	}
	m.streams.DisconnectParticipant(pid)
	if s.State == store.StateReady {
		if err := m.provision(ctx, s); err != nil {
			m.log.Warn("update session tokens after revoke", "session", s.ID, "err", err)
		}
	}
	typ := "share.revoked"
	if p.Kind == store.ParticipantShadow {
		typ = "shadow.ended"
	}
	m.event(s.ID, typ, a, map[string]any{"participant_id": pid, "kind": p.Kind, "mode": p.Mode})
	return nil
}

// expireShares revokes participants past their expiry (reaper).
func (m *Manager) expireShares(ctx context.Context) {
	ps, err := m.st.ExpireParticipants(ctx)
	if err != nil {
		m.log.Warn("expire shares", "err", err)
		return
	}
	touched := map[string]bool{}
	for _, p := range ps {
		m.streams.DisconnectParticipant(p.ID)
		typ := "share.expired"
		if p.Kind == store.ParticipantShadow {
			typ = "shadow.ended"
		}
		m.event(p.SessionID, typ, System, map[string]any{"participant_id": p.ID, "kind": p.Kind})
		touched[p.SessionID] = true
	}
	for id := range touched {
		m.goBackground(func() { m.reprovision(id) })
	}
}

// auditToken is the per-session bearer token of the Selkies audit webhook.
func (m *Manager) auditToken(sessionID string) string {
	return m.keys.Sign("selkies-audit", sessionID)
}
