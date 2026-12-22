package crypto

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadOrCreateKeyAndRoundTrip(t *testing.T) {
	t.Parallel()

	keyPath := filepath.Join(t.TempDir(), "nested", "encryption.key")
	key1, err := LoadOrCreateKey(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreateKey create: %v", err)
	}
	if len(key1) != 32 {
		t.Fatalf("key length = %d, want 32", len(key1))
	}

	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat key: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("key perm = %o, want 0600", perm)
	}

	key2, err := LoadOrCreateKey(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreateKey reload: %v", err)
	}
	if !bytes.Equal(key1, key2) {
		t.Fatal("reloaded key differs from created key")
	}

	plain := []byte(`{"access_token":"secret-value","email":"dev@example.com"}`)
	ct1, err := Encrypt(key1, plain)
	if err != nil {
		t.Fatalf("Encrypt 1: %v", err)
	}
	ct2, err := Encrypt(key1, plain)
	if err != nil {
		t.Fatalf("Encrypt 2: %v", err)
	}
	if bytes.Equal(ct1, ct2) {
		t.Fatal("two encryptions of same plaintext produced identical ciphertext")
	}

	got, err := Decrypt(key1, ct1)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted = %q, want %q", got, plain)
	}

	// Tampering with ciphertext must fail authentication.
	ct1[len(ct1)-1] ^= 0xFF
	if _, err := Decrypt(key1, ct1); err == nil {
		t.Fatal("expected error decrypting tampered ciphertext")
	}
}

func TestPassphraseRoundTripAndTamperRejection(t *testing.T) {
	t.Parallel()

	plain := []byte(`{"version":1,"accounts":[{"alias":"work"}]}`)
	sealed, err := EncryptWithPassphrase("correct-horse-battery", plain)
	if err != nil {
		t.Fatalf("EncryptWithPassphrase: %v", err)
	}

	got, err := DecryptWithPassphrase("correct-horse-battery", sealed)
	if err != nil {
		t.Fatalf("DecryptWithPassphrase: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted = %q, want %q", got, plain)
	}

	if _, err := DecryptWithPassphrase("wrong-passphrase", sealed); err == nil {
		t.Fatal("expected error with wrong passphrase")
	}

	// Tamper with header AAD (salt byte) -> must fail GCM authentication.
	tamperedHeader := append([]byte(nil), sealed...)
	tamperedHeader[15] ^= 0x01
	if _, err := DecryptWithPassphrase("correct-horse-battery", tamperedHeader); err == nil {
		t.Fatal("expected error when bundle header is tampered")
	}

	if _, err := EncryptWithPassphrase("   ", plain); err == nil {
		t.Fatal("expected empty passphrase to fail")
	}
}
