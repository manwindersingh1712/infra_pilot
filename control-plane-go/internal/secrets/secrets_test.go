package secrets

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
)

func box(t *testing.T) *Box {
	t.Helper()
	b, err := New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRoundTrip(t *testing.T) {
	b := box(t)
	enc, err := b.Encrypt("s3cret value")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "enc:v1:") || strings.Contains(enc, "s3cret") || !IsEncrypted(enc) {
		t.Fatalf("enc = %q", enc)
	}
	if got, err := b.Decrypt(enc); err != nil || got != "s3cret value" {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestEncryptUsesFreshNonce(t *testing.T) {
	b := box(t)
	x, _ := b.Encrypt("same")
	y, _ := b.Encrypt("same")
	if x == y {
		t.Fatal("two encryptions of the same value must differ")
	}
}

func TestPlainTextPassesThrough(t *testing.T) {
	if got, err := box(t).Decrypt("legacy-plain"); err != nil || got != "legacy-plain" {
		t.Fatalf("got %q err %v", got, err)
	}
	if IsEncrypted("legacy-plain") {
		t.Fatal("plain text reported as encrypted")
	}
}

func TestTamperedOrWrongKeyFails(t *testing.T) {
	b := box(t)
	enc, _ := b.Encrypt("v")
	tampered := enc[:len(enc)-2] + "AA"
	if _, err := b.Decrypt(tampered); err == nil {
		t.Fatal("tampered value must not decrypt")
	}
	other, _ := New(bytes.Repeat([]byte{8}, 32))
	if _, err := other.Decrypt(enc); err == nil {
		t.Fatal("wrong key must not decrypt")
	}
	if _, err := b.Decrypt("enc:v1:%%%"); err == nil {
		t.Fatal("bad base64 must fail")
	}
}

func TestNewRejectsWrongKeySize(t *testing.T) {
	if _, err := New(make([]byte, 16)); err == nil {
		t.Fatal("16-byte key must be rejected (AES-256 only)")
	}
}

func TestRandomPassword(t *testing.T) {
	a, err := RandomPassword()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := RandomPassword()
	if len(a) != 32 || a == b || strings.ContainsAny(a, "+/=\"'$ ") {
		t.Fatalf("a=%q b=%q", a, b)
	}
}

func TestRandomPasswordStartsAlphanumeric(t *testing.T) {
	for range 2000 {
		p, err := RandomPassword()
		if err != nil {
			t.Fatal(err)
		}
		if len(p) != 32 || p[0] == '-' || p[0] == '_' {
			t.Fatalf("password %q must be 32 chars and not start with - or _", p)
		}
	}
}

func TestFingerprint(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	fp := Fingerprint(key)
	// sha256 of 32 bytes of 0x07, first 12 hex chars.
	sum := sha256.Sum256(key)
	if want := hex.EncodeToString(sum[:])[:12]; fp != want || len(fp) != 12 {
		t.Fatalf("fp=%q want %q", fp, want)
	}
	if Fingerprint(key) != fp {
		t.Fatal("not stable")
	}
	if Fingerprint(bytes.Repeat([]byte{8}, 32)) == fp {
		t.Fatal("different keys, same fingerprint")
	}
	for _, leak := range []string{hex.EncodeToString(key), base64.StdEncoding.EncodeToString(key)} {
		if strings.Contains(leak, fp) || strings.Contains(fp, leak) {
			t.Fatalf("fingerprint %q shares material with the key", fp)
		}
	}
}

// CTO ruling 2026-12-30 (build cache isolation): DeriveKey is HKDF-SHA256,
// empty salt, info = label, 32 bytes. The vectors were computed once and
// pinned (cross-checked against an independent RFC 5869 implementation);
// they must never change (every cache key and secrets-hash would).
func TestDeriveKeyKnownAnswer(t *testing.T) {
	master := make([]byte, 32)
	for i := range master {
		master[i] = byte(i + 1) // 0x01..0x20
	}
	for label, want := range map[string]string{
		"build-cache-key":    "515eda8d05ae2373d76972697f63aa568cb138489cff910de77cb444ea3c3873",
		"build-secrets-hash": "11464670db944732731c85496138e8efb011bbe2660f619b90acef4d77e9b994",
	} {
		got, err := DeriveKey(master, label)
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(got) != want {
			t.Errorf("%s: %x, want %s", label, got, want)
		}
	}
}

func TestDeriveKeyLabelsDifferAndInputsAreChecked(t *testing.T) {
	master := bytes.Repeat([]byte{7}, 32)
	a, err := DeriveKey(master, "build-cache-key")
	if err != nil {
		t.Fatal(err)
	}
	b, err := DeriveKey(master, "build-secrets-hash")
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 32 || len(b) != 32 || bytes.Equal(a, b) || bytes.Equal(a, master) {
		t.Fatalf("a %x b %x", a, b)
	}
	for _, m := range [][]byte{nil, make([]byte, 16), make([]byte, 31), make([]byte, 33)} {
		if _, err := DeriveKey(m, "build-cache-key"); err == nil {
			t.Errorf("master of %d bytes accepted", len(m))
		}
	}
	if _, err := DeriveKey(master, ""); err == nil {
		t.Error("empty label accepted")
	}
}
