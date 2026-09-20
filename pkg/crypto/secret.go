package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
)

type SecretManager interface {
	Encrypt(value string) (string, error)
	Decrypt(value string) (string, error)
}

const KeySize = 32

var (
	ErrInvalidKeySize  = fmt.Errorf("encryption key must be %d bytes", KeySize)
	ErrInvalidCipher   = errors.New("ciphertext is malformed")
	ErrDecryptionFaild = errors.New("ciphertext could not be decrypted with the configured key")
)

type AESSecretManager struct {
	aead cipher.AEAD
}

func ParseKey(encoded string) ([]byte, error) {
	for _, dec := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err := dec.DecodeString(encoded); err == nil && len(key) == KeySize {
			return key, nil
		}
	}
	if len(encoded) == KeySize {
		return []byte(encoded), nil
	}
	return nil, ErrInvalidKeySize
}

func NewAESSecretManager(key []byte) (*AESSecretManager, error) {
	if len(key) != KeySize {
		return nil, ErrInvalidKeySize
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create gcm: %w", err)
	}
	return &AESSecretManager{aead: aead}, nil
}

func (m *AESSecretManager) Encrypt(value string) (string, error) {
	nonce := make([]byte, m.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	sealed := m.aead.Seal(nonce, nonce, []byte(value), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (m *AESSecretManager) Decrypt(value string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return "", ErrInvalidCipher
	}
	if len(raw) < m.aead.NonceSize() {
		return "", ErrInvalidCipher
	}
	nonce, ciphertext := raw[:m.aead.NonceSize()], raw[m.aead.NonceSize():]
	plaintext, err := m.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", ErrDecryptionFaild
	}
	return string(plaintext), nil
}

func GenerateKey() (string, error) {
	key := make([]byte, KeySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return "", fmt.Errorf("generate key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(key), nil
}
