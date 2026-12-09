package recordings

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/store"
)

func TestValidateTemplate(t *testing.T) {
	if err := ValidateTemplate(Defaults().PathTemplate); err != nil {
		t.Errorf("default: %v", err)
	}
	for _, ok := range []string{"{recording_id}.mp4", "rec/{session_id}/{seq}"} {
		if err := ValidateTemplate(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "/abs/{recording_id}", "../{recording_id}", "a\\{recording_id}",
		"{username}.mp4", "{session_id}.mp4", "{recording_id}{nope}", strings.Repeat("x", 301)} {
		if ValidateTemplate(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestObjectKey(t *testing.T) {
	uid := "u-1"
	r := &store.Recording{ID: "r1", SessionID: "abc", UserID: &uid, Username: "../Jo Smith/..", WorkspaceName: "Fire fox",
		Seq: 7, StartedAt: time.Date(2026, 2, 3, 23, 0, 0, 0, time.FixedZone("x", -3600))}
	got := ObjectKey(Defaults().PathTemplate, r)
	if got != "2026/02/04/Jo_Smith/abc-007.mp4" {
		t.Errorf("key = %q", got)
	}
	if got := ObjectKey("{workspace}/{user_id}/{recording_id}", r); got != "Fire_fox/u-1/r1.mp4" {
		t.Errorf("key = %q", got)
	}
}

func TestMediaToken(t *testing.T) {
	keys, err := auth.NewKeys(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := New(nil, keys, t.TempDir())
	now := time.Now()
	tok := s.MediaToken("rec", ModeDownload, "user:u1", now.Add(time.Hour))
	l, err := s.ParseMediaToken(tok, now)
	if err != nil || l.RecordingID != "rec" || l.Mode != ModeDownload || l.Principal != "user:u1" {
		t.Fatalf("parse = %+v, %v", l, err)
	}
	if _, err := s.ParseMediaToken(tok, now.Add(2*time.Hour)); err == nil {
		t.Error("expired token accepted")
	}
	if _, err := s.ParseMediaToken(tok[:len(tok)-2]+"xx", now); err == nil {
		t.Error("tampered token accepted")
	}
}
