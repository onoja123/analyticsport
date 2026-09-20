package crypto

import (
	"encoding/base64"
	"strings"
	"testing"
)

func newTestManager(t *testing.T) *AESSecretManager {
	t.Helper()
	encoded, err := GenerateKey()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	key, err := ParseKey(encoded)
	if err != nil {
		t.Fatalf("parse key: %v", err)
	}
	manager, err := NewAESSecretManager(key)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	return manager
}

func TestAESSecretManagerRoundTrip(t *testing.T) {
	manager := newTestManager(t)

	tests := []struct {
		name  string
		value string
	}{
		{"empty", ""},
		{"token", "vercel_pat_abc123"},
		{"unicode", "clé-secrète-🔐"},
		{"long", strings.Repeat("a", 8192)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ciphertext, err := manager.Encrypt(tc.value)
			if err != nil {
				t.Fatalf("encrypt: %v", err)
			}
			if tc.value != "" && strings.Contains(ciphertext, tc.value) {
				t.Fatal("ciphertext contains the plaintext")
			}

			plaintext, err := manager.Decrypt(ciphertext)
			if err != nil {
				t.Fatalf("decrypt: %v", err)
			}
			if plaintext != tc.value {
				t.Fatalf("round trip mismatch: got %q, want %q", plaintext, tc.value)
			}
		})
	}
}

func TestAESSecretManagerNonceIsUnique(t *testing.T) {
	manager := newTestManager(t)

	first, err := manager.Encrypt("same-value")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	second, err := manager.Encrypt("same-value")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if first == second {
		t.Fatal("encrypting the same value twice produced identical ciphertext")
	}
}

func TestAESSecretManagerRejectsForeignCiphertext(t *testing.T) {
	original := newTestManager(t)
	other := newTestManager(t)

	ciphertext, err := original.Encrypt("provider-token")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}

	if _, err := other.Decrypt(ciphertext); err == nil {
		t.Fatal("a different key decrypted the ciphertext")
	}
}

func TestAESSecretManagerRejectsTamperedCiphertext(t *testing.T) {
	manager := newTestManager(t)

	ciphertext, err := manager.Encrypt("provider-token")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}

	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	raw[len(raw)-1] ^= 0xff

	if _, err := manager.Decrypt(base64.StdEncoding.EncodeToString(raw)); err == nil {
		t.Fatal("tampered ciphertext was accepted")
	}
}

func TestParseKey(t *testing.T) {
	raw := strings.Repeat("k", KeySize)

	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{"standard base64", base64.StdEncoding.EncodeToString([]byte(raw)), false},
		{"raw url base64", base64.RawURLEncoding.EncodeToString([]byte(raw)), false},
		{"raw 32 bytes", raw, false},
		{"too short", base64.StdEncoding.EncodeToString([]byte("short")), true},
		{"not base64 and wrong length", "!!!", true},
		{"empty", "", true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key, err := ParseKey(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(key) != KeySize {
				t.Fatalf("key length = %d, want %d", len(key), KeySize)
			}
		})
	}
}

func TestNewAESSecretManagerRejectsWrongKeySize(t *testing.T) {
	if _, err := NewAESSecretManager([]byte("too-short")); err == nil {
		t.Fatal("expected an error for a short key")
	}
}
