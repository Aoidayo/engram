//go:build engramclient && cgo

package web

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"git.nite07.com/nite/engram/internal/decksync"
)

func TestLocalProfileFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	vault := localProfileStore(dir)
	user, other := "local-one", "local-two"
	for _, value := range []string{"first device key", "replacement device key"} {
		if _, err := vault(user, 1, []byte(value)); err != nil {
			t.Fatal("write local profile", err)
		}
		data, err := vault(user, 0, nil)
		if err != nil || string(data) != value {
			t.Fatal("read local profile", err)
		}
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal("stat profile directory", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatal("profile directory permissions", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(localProfilePath(dir, user)) {
		t.Fatal("unexpected local profile files", err, entries)
	}
	info, err = entries[0].Info()
	if err != nil {
		t.Fatal("stat profile file", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatal("profile file permissions", info.Mode().Perm())
	}
	if data, err := vault(other, 0, nil); err != nil || len(data) != 0 {
		t.Fatal("another local user read saved profile", err)
	}
	if _, err := vault(other, 1, []byte("second local profile")); err != nil {
		t.Fatal(err)
	}
	if _, err := vault(user, 2, nil); err != nil {
		t.Fatal(err)
	}
	if data, err := vault(user, 0, nil); err != nil || len(data) != 0 {
		t.Fatal("profile deletion failed", err)
	}
	if data, err := vault(other, 0, nil); err != nil || !bytes.Equal(data, []byte("second local profile")) {
		t.Fatal("profile deletion crossed local user boundary", err)
	}
	if _, err := vault(other, 2, nil); err != nil {
		t.Fatal(err)
	}
	entries, err = os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatal("temporary or deleted profiles remain", err, entries)
	}
	if _, err := localProfileStore("relative")(user, 1, []byte("secret")); err == nil {
		t.Fatal("accepted a relative profile directory")
	}
}

func TestEnableClientSyncRequiresAbsoluteProfileDirectory(t *testing.T) {
	srv, _, _, _, _ := newNotesServer(t)
	if err := srv.EnableClientSync(decksync.Client{}, "relative"); err == nil {
		t.Fatal("accepted a relative local profile directory")
	}
}
