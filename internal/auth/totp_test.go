package auth

import (
	"strings"
	"testing"
	"time"
)

// RFC 6238 Appendix B test vectors (SHA-1, 8 digits there; we use the last 6).
func TestTOTPVectors(t *testing.T) {
	secret := b32.EncodeToString([]byte("12345678901234567890"))
	cases := map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"}
	for ts, want := range cases {
		got, err := TOTPCode(secret, time.Unix(ts, 0))
		if err != nil || got != want {
			t.Errorf("t=%d: got %s, want %s (%v)", ts, got, want, err)
		}
	}
}

func TestVerifyTOTPReplayAndSkew(t *testing.T) {
	secret := NewTOTPSecret()
	now := time.Unix(1_800_000_000, 0)
	code, _ := TOTPCode(secret, now)
	step, ok := VerifyTOTP(secret, code, now, 0)
	if !ok {
		t.Fatal("current code rejected")
	}
	if _, ok := VerifyTOTP(secret, code, now, step); ok {
		t.Fatal("replayed code accepted")
	}
	prev, _ := TOTPCode(secret, now.Add(-30*time.Second))
	if _, ok := VerifyTOTP(secret, prev, now, 0); !ok {
		t.Fatal("previous step should be accepted (clock skew)")
	}
	old, _ := TOTPCode(secret, now.Add(-90*time.Second))
	if _, ok := VerifyTOTP(secret, old, now, 0); ok {
		t.Fatal("code three steps old accepted")
	}
	if _, ok := VerifyTOTP(secret, "12345", now, 0); ok {
		t.Fatal("short code accepted")
	}
	if !strings.HasPrefix(TOTPURL("webtopUI", "alice", secret), "otpauth://totp/webtopUI:alice?") {
		t.Fatal("bad otpauth url")
	}
}

func TestRecoveryCodesAndAPIKeys(t *testing.T) {
	codes := NewRecoveryCodes(10)
	if len(codes) != 10 || len(codes[0]) != 14 {
		t.Fatalf("codes: %v", codes)
	}
	if NormalizeRecoveryCode(" "+strings.ToUpper(strings.ReplaceAll(codes[0], "-", ""))+" ") != codes[0] {
		t.Fatal("normalize")
	}
	k, p := NewAPIKey()
	if !LooksLikeAPIKey(k) || !strings.HasPrefix(k, "wtui_"+p+"_") {
		t.Fatalf("api key %q prefix %q", k, p)
	}
	if LooksLikeAPIKey("wtui_short") || LooksLikeAPIKey("Bearer xyz") {
		t.Fatal("bad keys accepted")
	}
}
