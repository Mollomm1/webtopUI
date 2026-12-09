package sessions

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	_ "image/png" // screenshots are PNG
	"net/http"
	"time"

	"golang.org/x/image/draw"

	"webtopui/internal/policy"
	"webtopui/internal/store"
)

const (
	thumbWidth    = 480
	thumbMaxAge   = 20 * time.Second
	thumbFailWait = time.Minute
)

// ErrNoThumbnail means the session cannot show a screenshot now.
var ErrNoThumbnail = errors.New("no screenshot available")

type thumb struct {
	jpeg []byte
	at   time.Time
	err  error
}

// CanScreenshot reports whether a session was launched with the computer-use
// token screenshots need (sessions launched before v0.4 were not).
func CanScreenshot(s *store.Session) bool {
	_, ok := s.ResolvedPolicy[policy.Recording]
	return ok && s.State == store.StateReady
}

// Thumbnail returns a small JPEG of a ready session's screen, at most
// thumbMaxAge old.
func (m *Manager) Thumbnail(ctx context.Context, s *store.Session) ([]byte, time.Time, error) {
	if !CanScreenshot(s) {
		return nil, time.Time{}, ErrNoThumbnail
	}
	m.thumbMu.Lock()
	t, ok := m.thumbs[s.ID]
	m.thumbMu.Unlock()
	if ok && t.err == nil && time.Since(t.at) < thumbMaxAge {
		return t.jpeg, t.at, nil
	}
	if ok && t.err != nil && time.Since(t.at) < thumbFailWait {
		return nil, time.Time{}, ErrNoThumbnail
	}
	select {
	case m.thumbSem <- struct{}{}:
		defer func() { <-m.thumbSem }()
	case <-ctx.Done():
		return nil, time.Time{}, ctx.Err()
	}
	// Another request may have refreshed it while we waited.
	m.thumbMu.Lock()
	t, ok = m.thumbs[s.ID]
	m.thumbMu.Unlock()
	if ok && t.err == nil && time.Since(t.at) < thumbMaxAge {
		return t.jpeg, t.at, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	b, err := m.screenshot(cctx, s)
	nt := &thumb{jpeg: b, at: time.Now(), err: err}
	m.thumbMu.Lock()
	m.thumbs[s.ID] = nt
	m.thumbMu.Unlock()
	if err != nil {
		m.log.Debug("session screenshot", "session", s.ID, "err", err)
		return nil, time.Time{}, ErrNoThumbnail
	}
	return b, nt.at, nil
}

func (m *Manager) screenshot(ctx context.Context, s *store.Session) ([]byte, error) {
	var out struct {
		Data  string `json:"data"`
		Error string `json:"error"`
	}
	if err := m.cuCall(ctx, s, http.MethodPost, "/computer-use", map[string]any{"action": "screenshot"}, &out); err != nil {
		return nil, err
	}
	if out.Error != "" {
		return nil, errors.New(out.Error)
	}
	raw, err := base64.StdEncoding.DecodeString(out.Data)
	if err != nil {
		return nil, err
	}
	return Downscale(raw, thumbWidth)
}

// Downscale decodes an image and re-encodes it as a JPEG at most width wide.
func Downscale(raw []byte, width int) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 {
		return nil, errors.New("unexpected screenshot size")
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > width {
		h = h * width / w
		w = width
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, max(h, 1)))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 72}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// forgetThumbnail drops a session's cached screenshot.
func (m *Manager) forgetThumbnail(id string) {
	m.thumbMu.Lock()
	delete(m.thumbs, id)
	m.thumbMu.Unlock()
}
