package provider

import (
	"bytes"
	"crypto"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/crypto/openpgp"
	"golang.org/x/crypto/openpgp/armor"
	"golang.org/x/crypto/openpgp/packet"
)

// SigningKey is a registry-managed key. It does not attest to upstream origin.
type SigningKey struct {
	entity *openpgp.Entity
}

func LoadOrCreateSigningKey(dir string) (*SigningKey, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("signing key directory must be absolute")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("signing key directory must be private")
	}
	file := filepath.Join(dir, "provider-signing-key.asc")
	key, err := readSigningKey(file)
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	entity, err := openpgp.NewEntity("TF Platform Provider Registry", "", "", &packet.Config{DefaultHash: crypto.SHA256})
	if err != nil {
		return nil, err
	}
	temp, err := os.CreateTemp(dir, ".provider-signing-key-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(temp.Name())
	encoded, err := armor.Encode(temp, openpgp.PrivateKeyType, nil)
	if err == nil {
		err = entity.SerializePrivate(encoded, nil)
		if closeErr := encoded.Close(); err == nil {
			err = closeErr
		}
	}
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if err := os.Link(temp.Name(), file); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	return readSigningKey(file)
}

func readSigningKey(filename string) (*SigningKey, error) {
	info, err := os.Lstat(filename)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1<<20 {
		return nil, errors.New("invalid signing key file permissions")
	}
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	entities, err := openpgp.ReadArmoredKeyRing(file)
	if err != nil || len(entities) != 1 || entities[0].PrivateKey == nil || entities[0].PrivateKey.Encrypted {
		return nil, errors.New("invalid provider signing key")
	}
	return &SigningKey{entity: entities[0]}, nil
}

func (k *SigningKey) PublicKey() (string, error) {
	var out bytes.Buffer
	writer, err := armor.Encode(&out, openpgp.PublicKeyType, nil)
	if err != nil {
		return "", err
	}
	if err := k.entity.Serialize(writer); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	return out.String(), nil
}

func (k *SigningKey) Fingerprint() string {
	return fmt.Sprintf("%X", k.entity.PrimaryKey.Fingerprint)
}

func (k *SigningKey) Sign(content []byte) ([]byte, error) {
	var signature bytes.Buffer
	err := openpgp.DetachSign(&signature, k.entity, bytes.NewReader(content), &packet.Config{DefaultHash: crypto.SHA256})
	return signature.Bytes(), err
}
