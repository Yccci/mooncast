package m115

import "testing"

func TestEncodeProducesCiphertext(t *testing.T) {
	key := GenerateKey()
	plain := []byte(`{"pickcode":"abc123"}`)
	enc := Encode(plain, key)
	if enc == "" {
		t.Fatal("empty ciphertext")
	}
	if enc == string(plain) {
		t.Fatal("ciphertext should not match plaintext")
	}
	if _, err := Decode("%%%", key); err == nil {
		t.Fatal("invalid base64 should fail")
	}
}
