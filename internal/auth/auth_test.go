package auth

import (
	"strings"
	"testing"
)

func TestPasswordHashRoundTrip(t *testing.T) {
	h, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=2,p=2$") {
		t.Fatalf("unexpected hash format %q", h)
	}
	if ok, err := VerifyPassword(h, "correct horse battery staple"); !ok || err != nil {
		t.Fatalf("verify failed: %v %v", ok, err)
	}
	if ok, _ := VerifyPassword(h, "wrong"); ok {
		t.Fatal("wrong password accepted")
	}
	if _, err := VerifyPassword("$bcrypt$x", "x"); err == nil {
		t.Fatal("expected error for foreign hash")
	}
}

func TestPasswordPolicy(t *testing.T) {
	p := PasswordPolicy{MinLength: 10}
	bad := map[string]string{
		"short1A":          "too short",
		"alllowercase":     "one class",
		"Administrator1":   "", // fine
		"administrator":    "equals username",
		"aaaaaaaaaaaaaaaa": "", // 16+ chars passphrase
	}
	for pw, why := range bad {
		err := p.Check(pw, "administrator")
		if why == "" && err != nil {
			t.Errorf("%q rejected: %v", pw, err)
		}
		if why != "" && err == nil {
			t.Errorf("%q accepted, want rejection (%s)", pw, why)
		}
	}
}

func TestSealAndSign(t *testing.T) {
	k, err := NewKeys([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	s := k.Seal([]byte("hunter2"), []byte("sess1"))
	if got, err := k.Open(s, []byte("sess1")); err != nil || string(got) != "hunter2" {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := k.Open(s, []byte("sess2")); err == nil {
		t.Fatal("sealed value opened with another associated data")
	}
	signed := k.Sign("p", "a.b.c")
	if v, ok := k.Verify("p", signed); !ok || v != "a.b.c" {
		t.Fatalf("verify: %q %v", v, ok)
	}
	if _, ok := k.Verify("other", signed); ok {
		t.Fatal("signature valid for another purpose")
	}
	if _, ok := k.Verify("p", signed+"x"); ok {
		t.Fatal("tampered signature accepted")
	}
}

func TestRandomID(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := RandomID(16)
		if len(id) != 16 || strings.Trim(id, "abcdefghijklmnopqrstuvwxyz234567") != "" {
			t.Fatalf("bad id %q", id)
		}
		if seen[id] {
			t.Fatal("duplicate id")
		}
		seen[id] = true
	}
}
