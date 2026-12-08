package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/hkdf"
)

// RandomToken returns n random bytes, URL-safe base64 encoded.
func RandomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// RandomID returns a lowercase base32 id of n characters (5 bits each),
// usable as a DNS label.
func RandomID(n int) string {
	b := make([]byte, (n*5+7)/8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return strings.ToLower(b32.EncodeToString(b))[:n]
}

// HashToken is the stored form of a bearer token.
func HashToken(tok string) []byte {
	h := sha256.Sum256([]byte(tok))
	return h[:]
}

// Keys derived from the master secret.
type Keys struct {
	sign []byte
	aead cipher.AEAD
}

// LoadOrCreateSecret returns secret if set; otherwise reads dataDir/secret.key,
// creating it with 32 random bytes on first start.
func LoadOrCreateSecret(secret, dataDir string) ([]byte, error) {
	if secret != "" {
		if len(secret) < 32 {
			return nil, errors.New("secret_key must be at least 32 characters")
		}
		return []byte(secret), nil
	}
	p := filepath.Join(dataDir, "secret.key")
	b, err := os.ReadFile(p)
	if err == nil {
		k, err := hex.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(k) < 32 {
			return nil, fmt.Errorf("%s is corrupt", p)
		}
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("write %s: %w", p, err)
	}
	defer f.Close()
	if _, err := f.WriteString(hex.EncodeToString(k) + "\n"); err != nil {
		return nil, err
	}
	return k, nil
}

// NewKeys derives the signing and encryption keys from master.
func NewKeys(master []byte) (*Keys, error) {
	derive := func(info string) []byte {
		k := make([]byte, 32)
		if _, err := io.ReadFull(hkdf.New(sha256.New, master, nil, []byte(info)), k); err != nil {
			panic(err)
		}
		return k
	}
	block, err := aes.NewCipher(derive("webtopui/seal/v1"))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Keys{sign: derive("webtopui/sign/v1"), aead: aead}, nil
}

// Seal encrypts plaintext with AES-GCM; ad binds it to a context (e.g. a session id).
func (k *Keys) Seal(plaintext, ad []byte) []byte {
	nonce := make([]byte, k.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return k.aead.Seal(nonce, nonce, plaintext, ad)
}

// Open decrypts what Seal produced.
func (k *Keys) Open(sealed, ad []byte) ([]byte, error) {
	ns := k.aead.NonceSize()
	if len(sealed) < ns {
		return nil, errors.New("sealed value too short")
	}
	return k.aead.Open(nil, sealed[:ns], sealed[ns:], ad)
}

// Sign returns value + "." + base64(HMAC-SHA256(purpose, value)).
func (k *Keys) Sign(purpose, value string) string {
	return value + "." + base64.RawURLEncoding.EncodeToString(k.mac(purpose, value))
}

// Verify checks a Sign output and returns the value.
func (k *Keys) Verify(purpose, signed string) (string, bool) {
	i := strings.LastIndexByte(signed, '.')
	if i < 0 {
		return "", false
	}
	sig, err := base64.RawURLEncoding.DecodeString(signed[i+1:])
	if err != nil {
		return "", false
	}
	v := signed[:i]
	if !hmac.Equal(sig, k.mac(purpose, v)) {
		return "", false
	}
	return v, true
}

func (k *Keys) mac(purpose, value string) []byte {
	m := hmac.New(sha256.New, k.sign)
	m.Write([]byte(purpose))
	m.Write([]byte{0})
	m.Write([]byte(value))
	return m.Sum(nil)
}
