package secretbox

import (
	"strings"
	"testing"
)

func TestSecretBox_EncryptDecryptAndFailClosed(t *testing.T) {
	if _, err := EncryptSecretWithKey("secret", ""); err == nil {
		t.Fatal("expected error when key material is empty")
	}
	enc, err := EncryptSecretWithKey("my-git-token", "unit-test-master-key")
	if err != nil {
		t.Fatalf("EncryptSecretWithKey failed: %v", err)
	}
	if !strings.HasPrefix(enc, "enc:v1:") {
		t.Fatalf("expected enc:v1: prefix, got %q", enc)
	}
	dec, err := DecryptSecretWithKey(enc, "unit-test-master-key")
	if err != nil || dec != "my-git-token" {
		t.Fatalf("DecryptSecretWithKey mismatch: dec=%q err=%v", dec, err)
	}
	if _, err := DecryptSecretWithKey(enc, "wrong-key"); err == nil {
		t.Fatal("expected error when decrypting with wrong key")
	}
	if _, err := DecryptSecretWithKey("plain-text", "unit-test-master-key"); err == nil {
		t.Fatal("expected error without envelope prefix")
	}
	if !ConstantTimeCompare("abc", "abc") || ConstantTimeCompare("abc", "abd") {
		t.Fatal("ConstantTimeCompare mismatch")
	}
}
