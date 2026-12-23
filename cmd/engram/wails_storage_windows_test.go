//go:build wailsclient && windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveWailsClientStorageDefaults(t *testing.T) {
	configRoot := t.TempDir()
	localRoot := t.TempDir()
	storage, err := resolveWailsClientStorageFrom(nil, nil, configRoot, localRoot)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := storage.dataDir, filepath.Join(configRoot, "Engram", "local"); got != want {
		t.Errorf("dataDir = %q, want %q", got, want)
	}
	if got, want := storage.webviewDir, filepath.Join(localRoot, "Engram", "WebView2"); got != want {
		t.Errorf("webviewDir = %q, want %q", got, want)
	}
	if !storage.configurable {
		t.Error("default storage must be configurable")
	}
}

func TestResolveWailsClientStorageOverrides(t *testing.T) {
	configRoot := t.TempDir()
	localRoot := t.TempDir()
	environmentDir := filepath.Join(t.TempDir(), "environment")
	argumentDir := filepath.Join(t.TempDir(), "argument")
	lookup := func(key string) (string, bool) {
		if key == clientDataDirEnv {
			return environmentDir, true
		}
		return "", false
	}

	fromEnvironment, err := resolveWailsClientStorageFrom(nil, lookup, configRoot, localRoot)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fromEnvironment.dataDir, environmentDir; got != want {
		t.Errorf("environment dataDir = %q, want %q", got, want)
	}
	if fromEnvironment.configurable {
		t.Error("environment override must disable GUI changes")
	}

	fromArgument, err := resolveWailsClientStorageFrom([]string{"--data-dir=" + argumentDir}, lookup, configRoot, localRoot)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fromArgument.dataDir, argumentDir; got != want {
		t.Errorf("argument dataDir = %q, want %q", got, want)
	}
	if got, want := fromArgument.source, "command line"; got != want {
		t.Errorf("source = %q, want %q", got, want)
	}
}

func TestWailsClientStorageQueuesAndAppliesChange(t *testing.T) {
	configRoot := t.TempDir()
	localRoot := t.TempDir()
	storage, err := resolveWailsClientStorageFrom(nil, nil, configRoot, localRoot)
	if err != nil {
		t.Fatal(err)
	}
	writeStorageFixture(t, storage.dataDir, "engram.db", []byte("database"))
	writeStorageFixture(t, storage.dataDir, "client.json", []byte(`{"port":41234}`))
	writeStorageFixture(t, storage.dataDir, filepath.Join("media", "image.bin"), []byte("image"))
	writeStorageFixture(t, storage.dataDir, "sync-profile-example.json", []byte(`{"address":"https://sync.example.com"}`))
	target := filepath.Join(t.TempDir(), "profile data")

	view, err := storage.queueChange(target)
	if err != nil {
		t.Fatal(err)
	}
	if !view.RestartNeeded {
		t.Error("queued change must require a restart")
	}
	if _, err := os.Stat(storage.pendingPath()); err != nil {
		t.Fatalf("pending location was not written: %v", err)
	}

	changed, err := storage.applyPendingChange()
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Error("applyPendingChange reported no change")
	}
	for _, name := range []string{
		"engram.db",
		"client.json",
		filepath.Join("media", "image.bin"),
		"sync-profile-example.json",
	} {
		got, err := os.ReadFile(filepath.Join(target, name))
		if err != nil {
			t.Errorf("read migrated %s: %v", name, err)
			continue
		}
		want, err := os.ReadFile(filepath.Join(configRoot, "Engram", "local", name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("migrated %s differs from source", name)
		}
	}
	if _, err := os.Stat(filepath.Join(target, clientMigrationMarker)); !os.IsNotExist(err) {
		t.Errorf("migration marker remains: %v", err)
	}
	if _, err := os.Stat(storage.pendingPath()); !os.IsNotExist(err) {
		t.Errorf("pending location remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(configRoot, "Engram", "local", "engram.db")); err != nil {
		t.Errorf("source backup was removed: %v", err)
	}
	location, exists, err := readClientLocation(storage.locationPath())
	if err != nil || !exists {
		t.Fatalf("read committed location: exists=%v err=%v", exists, err)
	}
	if location.DataDir != target {
		t.Errorf("committed dataDir = %q, want %q", location.DataDir, target)
	}
	if storage.dataDir != target {
		t.Errorf("storage dataDir = %q, want %q", storage.dataDir, target)
	}
}

func TestWailsClientStorageRejectsUnsafeChanges(t *testing.T) {
	configRoot := t.TempDir()
	storage, err := resolveWailsClientStorageFrom(nil, nil, configRoot, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nonEmpty := filepath.Join(t.TempDir(), "non-empty")
	if err := os.MkdirAll(nonEmpty, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, "keep.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name string
		path string
		code string
	}{
		{"relative", "relative-data", "invalid_data_directory"},
		{"unchanged", storage.dataDir, "data_directory_unchanged"},
		{"nested", filepath.Join(storage.dataDir, "nested"), "data_directory_overlap"},
		{"ancestor", filepath.Dir(storage.dataDir), "data_directory_overlap"},
		{"non-empty", nonEmpty, "data_directory_not_empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := storage.queueChange(test.path)
			var storageErr *wailsClientStorageError
			if !errors.As(err, &storageErr) {
				t.Fatalf("queueChange error = %v, want storage error", err)
			}
			if storageErr.code != test.code {
				t.Errorf("error code = %q, want %q", storageErr.code, test.code)
			}
		})
	}

	override, err := resolveWailsClientStorageFrom(
		[]string{"--data-dir", filepath.Join(t.TempDir(), "override")},
		nil,
		configRoot,
		t.TempDir(),
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = override.queueChange(filepath.Join(t.TempDir(), "new"))
	var storageErr *wailsClientStorageError
	if !errors.As(err, &storageErr) || storageErr.code != "data_directory_overridden" {
		t.Errorf("override queueChange error = %v, want data_directory_overridden", err)
	}
}

func TestWailsClientStorageHTTPRequiresNativeOrigin(t *testing.T) {
	storage, err := resolveWailsClientStorageFrom(nil, nil, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler := storage.handler(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusTeapot)
	}))

	foreign := httptest.NewRequest(http.MethodPost, "http://wails.localhost"+clientStorageAPIPath,
		bytes.NewBufferString(`{"data_dir":"`+filepath.ToSlash(filepath.Join(t.TempDir(), "foreign"))+`"}`))
	foreign.Header.Set("Origin", "https://example.org")
	foreign.Header.Set("Content-Type", "application/json")
	foreignResponse := httptest.NewRecorder()
	handler.ServeHTTP(foreignResponse, foreign)
	if foreignResponse.Code != http.StatusForbidden {
		t.Errorf("foreign origin status = %d, want %d", foreignResponse.Code, http.StatusForbidden)
	}

	if _, err := os.Stat(storage.pendingPath()); !os.IsNotExist(err) {
		t.Fatalf("foreign request wrote pending location: %v", err)
	}

	target := filepath.Join(t.TempDir(), "native-target")
	body, err := json.Marshal(map[string]string{"data_dir": target})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://wails.localhost"+clientStorageAPIPath, bytes.NewReader(body))
	request.Header.Set("Origin", "http://wails.localhost")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("native origin status = %d, body = %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(storage.pendingPath()); err != nil {
		t.Fatalf("native request did not write pending location: %v", err)
	}
}

func writeStorageFixture(t *testing.T, root, relative string, content []byte) {
	t.Helper()
	path := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestWailsPreviousLibrary(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "com.engram.client.preview", "local")
	writeStorageFixture(t, legacy, "engram.db", []byte("existing"))
	for _, want := range []string{legacy, filepath.Join(root, "Engram", "local")} {
		writeStorageFixture(t, want, "engram.db", []byte("existing"))
		got, err := resolveWailsClientStorageFrom(nil, nil, root, t.TempDir())
		if err != nil || got.dataDir != want {
			t.Fatalf("storage=%+v err=%v want=%s", got, err, want)
		}
	}
}
