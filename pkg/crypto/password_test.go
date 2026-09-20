package crypto

import (
	"strings"
	"testing"
)

func TestPasswordHashAndVerify(t *testing.T) {
	hasher := NewPasswordHasher(DefaultArgon2idParams())

	const password = "correct-horse-battery-staple"
	hash, err := hasher.Hash(password)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}

	if strings.Contains(hash, password) {
		t.Fatal("hash contains the plaintext password")
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("hash is not argon2id encoded: %q", hash)
	}

	ok, err := hasher.Verify(password, hash)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !ok {
		t.Fatal("the correct password did not verify")
	}

	ok, err = hasher.Verify(password+"x", hash)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if ok {
		t.Fatal("an incorrect password verified")
	}
}

func TestPasswordHashIsSalted(t *testing.T) {
	hasher := NewPasswordHasher(DefaultArgon2idParams())

	first, err := hasher.Hash("same-password")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	second, err := hasher.Hash("same-password")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if first == second {
		t.Fatal("identical passwords produced identical hashes")
	}
}

func TestPasswordVerifyAcceptsOldParameters(t *testing.T) {
	weak := NewPasswordHasher(Argon2idParams{
		Memory: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32,
	})
	hash, err := weak.Hash("legacy-password")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}

	strong := NewPasswordHasher(DefaultArgon2idParams())
	ok, err := strong.Verify("legacy-password", hash)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !ok {
		t.Fatal("a hash written with older parameters failed to verify")
	}
}

func TestPasswordVerifyRejectsMalformedHash(t *testing.T) {
	hasher := NewPasswordHasher(DefaultArgon2idParams())

	tests := []string{
		"",
		"not-a-hash",
		"$argon2id$v=19$m=19456,t=2,p=1$onlyfourparts",
		"$bcrypt$v=19$m=19456,t=2,p=1$c2FsdA$aGFzaA",
		"$argon2id$v=99$m=19456,t=2,p=1$c2FsdA$aGFzaA",
	}

	for _, hash := range tests {
		if _, err := hasher.Verify("password", hash); err == nil {
			t.Errorf("malformed hash %q was accepted", hash)
		}
	}
}

func TestHashHexSeparatesFields(t *testing.T) {

	if HashHex("ab", "c") == HashHex("a", "bc") {
		t.Fatal("field boundaries are not preserved in the hash input")
	}
	if HashHex("a", "b") != HashHex("a", "b") {
		t.Fatal("hashing is not deterministic")
	}
}

func TestRandomTokenIsUnique(t *testing.T) {
	seen := make(map[string]struct{}, 100)
	for i := 0; i < 100; i++ {
		token, err := RandomToken(16)
		if err != nil {
			t.Fatalf("random token: %v", err)
		}
		if _, dup := seen[token]; dup {
			t.Fatal("RandomToken returned a duplicate")
		}
		seen[token] = struct{}{}
	}
}
