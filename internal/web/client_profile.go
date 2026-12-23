//go:build engramclient || wailsclient

package web

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// localProfilePath isolates saved connections by local user without using their
// identifier as a file name. The profile contains a device credential in plaintext.
func localProfilePath(dir, user string) string {
	digest := sha256.Sum256([]byte(user))
	return filepath.Join(dir, "sync-profile-"+hex.EncodeToString(digest[:16])+".json")
}

// localProfileStore uses the same actions as vaultFunc: 0 read, 1 replace, 2 delete.
// It stays entirely inside the client-owned data directory and never calls an OS credential store.
func localProfileStore(dir string) vaultFunc {
	return func(user string, action int, data []byte) ([]byte, error) {
		if dir == "" || !filepath.IsAbs(dir) || user == "" {
			return nil, errors.New("invalid local profile location")
		}
		path := localProfilePath(dir, user)
		switch action {
		case 0:
			value, err := os.ReadFile(path)
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return value, err
		case 1:
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, err
			}
			if err := os.Chmod(dir, 0o700); err != nil {
				return nil, err
			}
			tmp, err := os.CreateTemp(dir, ".sync-profile-*.tmp")
			if err != nil {
				return nil, err
			}
			name := tmp.Name()
			defer os.Remove(name)
			if err := tmp.Chmod(0o600); err != nil {
				tmp.Close()
				return nil, err
			}
			if _, err := tmp.Write(data); err != nil {
				tmp.Close()
				return nil, err
			}
			if err := tmp.Sync(); err != nil {
				tmp.Close()
				return nil, err
			}
			if err := tmp.Close(); err != nil {
				return nil, err
			}
			// Rename replaces the previous profile atomically so an interrupted
			// write cannot leave a truncated connection or selection.
			return nil, os.Rename(name, path)
		case 2:
			err := os.Remove(path)
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return nil, err
		default:
			return nil, errors.New("unknown local profile action")
		}
	}
}
