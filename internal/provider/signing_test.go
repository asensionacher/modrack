package provider

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/openpgp"
)

func TestSigningKeyPersistsAndVerifies(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "signing")
	key, err := LoadOrCreateSigningKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, err := LoadOrCreateSigningKey(dir)
	if err != nil || key.Fingerprint() != again.Fingerprint() {
		t.Fatalf("signing key was not persisted: %v", err)
	}
	public, err := key.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	ring, err := openpgp.ReadArmoredKeyRing(strings.NewReader(public))
	if err != nil {
		t.Fatal(err)
	}
	message := []byte("example checksums\n")
	signature, err := key.Sign(message)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openpgp.CheckDetachedSignature(ring, bytes.NewReader(message), bytes.NewReader(signature)); err != nil {
		t.Fatal(err)
	}
	if _, err := openpgp.CheckDetachedSignature(ring, strings.NewReader("changed"), bytes.NewReader(signature)); err == nil {
		t.Fatal("modified checksums passed signature verification")
	}
	if err := os.Chmod(filepath.Join(dir, "provider-signing-key.asc"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateSigningKey(dir); err == nil {
		t.Fatal("accepted a private key readable by other users")
	}
}
