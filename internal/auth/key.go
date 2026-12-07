package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// LoadSigningKey reads the installation seed or creates it with owner-only permissions.
func LoadSigningKey(path string) (ed25519.PrivateKey, error) {
	key, err := readSigningKey(path)
	if errors.Is(err, os.ErrNotExist) {
		if err = createSigningKey(path); err == nil || errors.Is(err, os.ErrExist) {
			key, err = readSigningKey(path)
		}
	}
	if err != nil {
		return nil, errors.New("cannot load auth_signing_key_file with owner-only permissions")
	}
	return key, nil
}

func readSigningKey(path string) (ed25519.PrivateKey, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != ed25519.SeedSize {
		return nil, errors.New("invalid signing key file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	seed, err := io.ReadAll(io.LimitReader(file, ed25519.SeedSize+1))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid signing seed")
	}
	defer clear(seed)
	return ed25519.NewKeyFromSeed(seed), nil
}

func createSigningKey(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".parcelvault-*.key")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	var seed [ed25519.SeedSize]byte
	rand.Read(seed[:])
	defer clear(seed[:])
	if _, err := file.Write(seed[:]); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// Publish the complete file atomically without overwriting a concurrent writer's key.
	return os.Link(file.Name(), path)
}
