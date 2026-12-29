// Package secrets encrypts env var values at rest with AES-256-GCM.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const prefix = "enc:v1:"

// Box encrypts and decrypts values with one key.
type Box struct{ aead cipher.AEAD }

// New takes the 32-byte AES-256 key. The caller passes the base64-decoded
// ENV_ENCRYPTION_KEY (config.Load decodes and length-checks it at startup).
func New(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("secrets: key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Encrypt returns "enc:v1:" + base64(nonce || ciphertext).
func (b *Box) Encrypt(plain string) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := b.aead.Seal(nonce, nonce, []byte(plain), nil)
	return prefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt reverses Encrypt. Values without the prefix are legacy plain text
// and are returned unchanged.
func (b *Box) Decrypt(value string) (string, error) {
	if !IsEncrypted(value) {
		return value, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, prefix))
	if err != nil {
		return "", errors.New("secrets: malformed encrypted value")
	}
	n := b.aead.NonceSize()
	if len(raw) < n {
		return "", errors.New("secrets: malformed encrypted value")
	}
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return "", errors.New("secrets: cannot decrypt value (wrong key or tampered)")
	}
	return string(plain), nil
}

// IsEncrypted reports whether value carries the "enc:v1:" prefix.
func IsEncrypted(value string) bool { return strings.HasPrefix(value, prefix) }

// RandomPassword returns 32 URL-safe characters (24 random bytes), safe to put
// in connection strings and shell-quoted commands. It never starts with '-'
// or '_', so an option parser cannot read it as a flag (SEC-3 T10).
func RandomPassword() (string, error) {
	buf := make([]byte, 24)
	for {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		p := base64.RawURLEncoding.EncodeToString(buf)
		if p[0] != '-' && p[0] != '_' {
			return p, nil
		}
	}
}

// Fingerprint returns the first 12 hex characters of sha256(key), a label to
// compare two copies of a key without printing it. 48 bits of a hash of a
// 256-bit key reveal nothing usable about the key.
func Fingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:])[:12]
}

// DeriveKey derives a 32-byte subkey of the 32-byte master key
// (ENV_ENCRYPTION_KEY) for one purpose: HKDF-SHA256, empty salt, info =
// label. Labels in use: "build-cache-key" (Railpack cache-key HMAC, Plan 4
// Task 5) and "build-secrets-hash" (Task 6). Rotating the master key changes
// every derived key.
func DeriveKey(master []byte, label string) ([]byte, error) {
	if len(master) != 32 {
		return nil, fmt.Errorf("derive key: master key must be 32 bytes, got %d", len(master))
	}
	if label == "" {
		return nil, errors.New("derive key: empty label")
	}
	return hkdf.Key(sha256.New, master, nil, label, 32)
}
