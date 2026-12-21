package wecomnotify

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
)

func testKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, secretKeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestEncryptDecryptSecretRoundTrip(t *testing.T) {
	key := testKey(t)
	plaintext := "bot-secret-测试-123"
	first, err := EncryptSecret(key, plaintext)
	if err != nil {
		t.Fatal(err)
	}
	second, err := EncryptSecret(key, plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if first == plaintext || strings.Contains(first, plaintext) {
		t.Fatal("ciphertext must not contain plaintext")
	}
	if first == second {
		t.Fatal("encryption must use a fresh random nonce")
	}
	if _, err := base64.StdEncoding.DecodeString(first); err != nil {
		t.Fatalf("ciphertext must be base64: %v", err)
	}
	decoded, err := DecryptSecret(key, first)
	if err != nil {
		t.Fatal(err)
	}
	if decoded != plaintext {
		t.Fatalf("decrypted = %q, want %q", decoded, plaintext)
	}
	other := testKey(t)
	if _, err := DecryptSecret(other, first); err == nil {
		t.Fatal("wrong key must fail decryption")
	}
}

func TestEncryptDecryptSecretEdgeCases(t *testing.T) {
	key := testKey(t)
	if out, err := EncryptSecret(key, ""); err != nil || out != "" {
		t.Fatalf("empty plaintext = %q, %v", out, err)
	}
	if out, err := DecryptSecret(key, ""); err != nil || out != "" {
		t.Fatalf("empty ciphertext = %q, %v", out, err)
	}
	if _, err := EncryptSecret([]byte("short"), "value"); err == nil {
		t.Fatal("short key must be rejected")
	}
	if _, err := DecryptSecret([]byte("short"), "value"); err == nil {
		t.Fatal("short key must be rejected")
	}
	if _, err := DecryptSecret(key, "not-base64"); err == nil {
		t.Fatal("invalid base64 must be rejected")
	}
	if _, err := DecryptSecret(key, base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("truncated ciphertext must be rejected")
	}
	tampered, err := EncryptSecret(key, "value")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(tampered)
	raw[len(raw)-1] ^= 0xff
	if _, err := DecryptSecret(key, base64.StdEncoding.EncodeToString(raw)); err == nil {
		t.Fatal("tampered ciphertext must fail authentication")
	}
}

func TestMaskSecret(t *testing.T) {
	if MaskSecret(false) != "" {
		t.Fatal("unconfigured secret must mask to empty")
	}
	masked := MaskSecret(true)
	if masked == "" || strings.Contains(masked, "value") {
		t.Fatalf("unexpected mask %q", masked)
	}
	if bytes.Contains([]byte(masked), []byte{0}) {
		t.Fatal("mask contains NUL byte")
	}
}
