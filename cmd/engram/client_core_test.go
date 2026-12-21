//go:build engramclient && cgo

package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestClientLocalLifecycle(t *testing.T) {
	dir := t.TempDir()
	// The client must use the directory supplied by the native shell, not env.
	t.Setenv("DB_DRIVER", "invalid")
	t.Setenv("DB_DSN", filepath.Join(dir, "wrong.db"))
	port, stop, err := startClient(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	url := fmt.Sprintf("http://127.0.0.1:%d/healthz", port)
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("health: %d", res.StatusCode)
	}
	syncURL := fmt.Sprintf("http://127.0.0.1:%d/api/v1/client/sync", port)
	denied, err := http.Post(syncURL, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	denied.Body.Close()
	if denied.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous sync status: %d", denied.StatusCode)
	}
	req, _ := http.NewRequest("GET", url, nil)
	req.Host = "example.com"
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatal("foreign host accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "wrong.db")); !os.IsNotExist(err) {
		t.Fatal("inherited server database")
	}
	if _, _, err := startClient(dir); err == nil {
		t.Fatal("second local core accepted")
	}
	stop()
	stop = nil
	next, closeCore, err := startClient(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeCore()
	if next != port {
		t.Fatal("local origin changed")
	}
}
