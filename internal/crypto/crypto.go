package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	keySize           = 32
	passphraseSaltLen = 16
	pbkdf2Iterations  = 200000
	exportMagic       = "AGYEXP1\n"
	exportHeaderLen   = len(exportMagic) + 4 + passphraseSaltLen
)

// LoadOrCreateKey loads an existing 32-byte hex-encoded AES-256 key from path,
// or generates and atomically persists a new one with 0600 permissions.
func LoadOrCreateKey(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		key, decodeErr := hex.DecodeString(strings.TrimSpace(string(data)))
		if decodeErr != nil {
			return nil, fmt.Errorf("decoding key %q: %w", path, decodeErr)
		}
		if len(key) != keySize {
			return nil, fmt.Errorf("invalid key length in %q: got %d, want %d", path, len(key), keySize)
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("reading key %q: %w", path, err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("creating key directory: %w", err)
	}

	key := make([]byte, keySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("generating random key: %w", err)
	}

	encoded := []byte(hex.EncodeToString(key) + "\n")
	if err := writeFileAtomic(path, encoded, 0o600); err != nil {
		return nil, fmt.Errorf("saving key %q: %w", path, err)
	}

	return key, nil
}

// Encrypt encrypts plaintext using AES-256-GCM with a random 12-byte nonce
// prefixed to the returned ciphertext.
func Encrypt(key, plaintext []byte) ([]byte, error) {
	if len(key) != keySize {
		return nil, fmt.Errorf("invalid key length: got %d, want %d", len(key), keySize)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("creating cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("creating gcm: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generating nonce: %w", err)
	}

	return gcm.Seal(nonce, nonce, plaintext, nil), nil
}

// Decrypt decrypts a nonce-prefixed AES-256-GCM ciphertext.
func Decrypt(key, ciphertext []byte) ([]byte, error) {
	if len(key) != keySize {
		return nil, fmt.Errorf("invalid key length: got %d, want %d", len(key), keySize)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("creating cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("creating gcm: %w", err)
	}

	minLen := gcm.NonceSize() + gcm.Overhead()
	if len(ciphertext) < minLen {
		return nil, errors.New("ciphertext too short")
	}

	nonce := ciphertext[:gcm.NonceSize()]
	sealed := ciphertext[gcm.NonceSize():]

	plaintext, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return nil, fmt.Errorf("decrypting payload: %w", err)
	}

	return plaintext, nil
}

// EncryptWithPassphrase encrypts plaintext using PBKDF2-HMAC-SHA256 + AES-256-GCM
// into a self-contained binary envelope suitable for cross-machine export.
func EncryptWithPassphrase(passphrase string, plaintext []byte) ([]byte, error) {
	if strings.TrimSpace(passphrase) == "" {
		return nil, errors.New("passphrase must not be empty")
	}

	salt := make([]byte, passphraseSaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, fmt.Errorf("generating salt: %w", err)
	}

	key := deriveKeyPBKDF2SHA256([]byte(passphrase), salt, pbkdf2Iterations, keySize)

	header := make([]byte, exportHeaderLen)
	copy(header[:len(exportMagic)], exportMagic)
	binary.BigEndian.PutUint32(header[len(exportMagic):len(exportMagic)+4], pbkdf2Iterations)
	copy(header[len(exportMagic)+4:], salt)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("creating cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("creating gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generating nonce: %w", err)
	}

	sealed := gcm.Seal(nonce, nonce, plaintext, header)
	out := make([]byte, 0, len(header)+len(sealed))
	out = append(out, header...)
	out = append(out, sealed...)
	return out, nil
}

// DecryptWithPassphrase decrypts an envelope produced by EncryptWithPassphrase.
func DecryptWithPassphrase(passphrase string, data []byte) ([]byte, error) {
	if strings.TrimSpace(passphrase) == "" {
		return nil, errors.New("passphrase must not be empty")
	}
	if len(data) <= exportHeaderLen {
		return nil, errors.New("encrypted bundle too short")
	}
	if string(data[:len(exportMagic)]) != exportMagic {
		return nil, errors.New("invalid bundle format (unexpected header)")
	}

	header := data[:exportHeaderLen]
	iterations := int(binary.BigEndian.Uint32(header[len(exportMagic) : len(exportMagic)+4]))
	if iterations < 10000 || iterations > 5000000 {
		return nil, fmt.Errorf("invalid PBKDF2 iteration count: %d", iterations)
	}
	salt := header[len(exportMagic)+4:]
	key := deriveKeyPBKDF2SHA256([]byte(passphrase), salt, iterations, keySize)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("creating cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("creating gcm: %w", err)
	}

	payload := data[exportHeaderLen:]
	minLen := gcm.NonceSize() + gcm.Overhead()
	if len(payload) < minLen {
		return nil, errors.New("encrypted bundle payload too short")
	}
	nonce := payload[:gcm.NonceSize()]
	sealed := payload[gcm.NonceSize():]

	plaintext, err := gcm.Open(nil, nonce, sealed, header)
	if err != nil {
		return nil, fmt.Errorf("decrypting bundle (wrong passphrase or corrupted file): %w", err)
	}
	return plaintext, nil
}

// deriveKeyPBKDF2SHA256 implements RFC 2898 PBKDF2 with HMAC-SHA256 using only Go stdlib.
func deriveKeyPBKDF2SHA256(password, salt []byte, iter, keyLen int) []byte {
	hashLen := sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen
	dk := make([]byte, 0, numBlocks*hashLen)

	var blockBuf [4]byte
	for block := 1; block <= numBlocks; block++ {
		binary.BigEndian.PutUint32(blockBuf[:], uint32(block))
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		mac.Write(blockBuf[:])
		u := mac.Sum(nil)

		t := make([]byte, len(u))
		copy(t, u)

		for i := 1; i < iter; i++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
