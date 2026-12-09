package secrets

import (
	"bytes"
	"testing"
)

func TestSealOpenBindsTenant(t *testing.T) {
	b, err := New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	ct, n, err := b.Seal("t1", "pw", []byte("hunter2"))
	if err != nil || bytes.Contains(ct, []byte("hunter2")) {
		t.Fatal("ciphertext leaks plaintext")
	}
	if v, err := b.Open("t1", "pw", ct, n); err != nil || string(v) != "hunter2" {
		t.Fatal(err)
	}
	if _, err := b.Open("t2", "pw", ct, n); err == nil {
		t.Fatal("ciphertext must not decrypt under another tenant")
	}
}
