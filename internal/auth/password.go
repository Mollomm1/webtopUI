// Package auth holds password hashing, password policy, random tokens,
// secret sealing and signed values.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters (OWASP 2024 minimum is m=19 MiB, t=2, p=1; we use more memory).
type argonParams struct {
	memory  uint32 // KiB
	time    uint32
	threads uint8
	keyLen  uint32
	saltLen uint32
}

var defaultParams = argonParams{memory: 64 * 1024, time: 2, threads: 2, keyLen: 32, saltLen: 16}

// HashPassword returns a PHC-format argon2id hash.
func HashPassword(pw string) (string, error) {
	p := defaultParams
	salt := make([]byte, p.saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, p.time, p.memory, p.threads, p.keyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.memory, p.time, p.threads,
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

var errBadHash = errors.New("invalid password hash")

// VerifyPassword checks pw against a PHC argon2id hash in constant time.
func VerifyPassword(hash, pw string) (bool, error) {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errBadHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errBadHash
	}
	var p argonParams
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memory, &p.time, &p.threads); err != nil {
		return false, errBadHash
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false, errBadHash
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil {
		return false, errBadHash
	}
	got := argon2.IDKey([]byte(pw), salt, p.time, p.memory, p.threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// dummyHash is verified against when a username does not exist, so a login
// for an unknown user takes as long as one for a known user.
var dummyHash, _ = HashPassword("webtopui-timing-equalizer")

// VerifyDummy burns the same time as VerifyPassword.
func VerifyDummy(pw string) { _, _ = VerifyPassword(dummyHash, pw) }

// PasswordPolicy validates new passwords.
type PasswordPolicy struct {
	MinLength int
}

// Check returns a human-readable reason when pw is not acceptable.
func (p PasswordPolicy) Check(pw, username string) error {
	if len([]rune(pw)) < p.MinLength {
		return fmt.Errorf("password must be at least %d characters", p.MinLength)
	}
	if len(pw) > 1024 {
		return errors.New("password must be at most 1024 bytes")
	}
	if username != "" && strings.EqualFold(pw, username) {
		return errors.New("password must not equal the username")
	}
	classes := 0
	var lower, upper, digit, other bool
	for _, r := range pw {
		switch {
		case unicode.IsLower(r):
			lower = true
		case unicode.IsUpper(r):
			upper = true
		case unicode.IsDigit(r):
			digit = true
		default:
			other = true
		}
	}
	for _, b := range []bool{lower, upper, digit, other} {
		if b {
			classes++
		}
	}
	// Long passphrases need no character classes; short ones need two.
	if len([]rune(pw)) < 16 && classes < 2 {
		return errors.New("password must mix at least two of: lowercase, uppercase, digits, symbols (or be 16+ characters)")
	}
	return nil
}
