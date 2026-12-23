//go:build wailsclient && windows

package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	clientLocationVersion   = 1
	clientLocationFileName  = "client-location.json"
	clientPendingFileName   = "client-location.pending.json"
	clientMigrationMarker   = ".engram-location-migration"
	clientDataDirEnv        = "ENGRAM_CLIENT_DATA_DIR"
	clientStorageAPIPath    = "/api/v1/client/storage"
	clientDataDirSourceFile = "settings"
)

type clientLocation struct {
	Version     int    `json:"version"`
	DataDir     string `json:"data_dir"`
	MigrationID string `json:"migration_id,omitempty"`
}

type wailsClientStorage struct {
	bootstrapDir string
	dataDir      string
	webviewDir   string
	source       string
	configurable bool
}

type wailsClientStorageView struct {
	DataDir       string `json:"data_dir"`
	WebviewDir    string `json:"webview_dir"`
	Source        string `json:"source"`
	Configurable  bool   `json:"configurable"`
	RestartNeeded bool   `json:"restart_needed,omitempty"`
}

type wailsClientStorageError struct {
	status int
	code   string
}

func (e *wailsClientStorageError) Error() string {
	return e.code
}

func resolveWailsClientStorage() (*wailsClientStorage, error) {
	configRoot, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("resolve Windows application data directory: %w", err)
	}
	localRoot, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("resolve Windows local application data directory: %w", err)
	}
	return resolveWailsClientStorageFrom(os.Args[1:], os.LookupEnv, configRoot, localRoot)
}

func resolveWailsClientStorageFrom(args []string, lookupEnv func(string) (string, bool), configRoot, localRoot string) (*wailsClientStorage, error) {
	bootstrapDir := filepath.Join(configRoot, "Engram")
	defaultDir := filepath.Join(bootstrapDir, "local")
	storage := &wailsClientStorage{
		bootstrapDir: bootstrapDir,
		dataDir:      defaultDir,
		webviewDir:   filepath.Join(localRoot, "Engram", "WebView2"),
		source:       "default",
		configurable: true,
	}

	override, found, err := clientDataDirArgument(args)
	if err != nil {
		return nil, err
	}
	source := "command line"
	if !found && lookupEnv != nil {
		override, found = lookupEnv(clientDataDirEnv)
		source = "environment"
	}
	if found {
		dataDir, err := absoluteClientDataDir(override)
		if err != nil {
			return nil, fmt.Errorf("resolve client data directory from %s: %w", source, err)
		}
		storage.dataDir = dataDir
		storage.source = source
		storage.configurable = false
		return storage, nil
	}

	location, exists, err := readClientLocation(filepath.Join(bootstrapDir, clientLocationFileName))
	if err != nil {
		return nil, err
	}
	if exists {
		storage.dataDir = location.DataDir
		storage.source = clientDataDirSourceFile
	} else if _, err := os.Stat(defaultDir); errors.Is(err, os.ErrNotExist) {
		// Reuse an existing Tauri library in place until the user selects a new directory.
		legacy := filepath.Join(configRoot, "com.engram.client.preview", "local")
		if _, err := os.Stat(filepath.Join(legacy, "engram.db")); err == nil {
			storage.dataDir = legacy
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("check previous Windows library: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("check Windows library: %w", err)
	}
	return storage, nil
}

func clientDataDirArgument(args []string) (string, bool, error) {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--data-dir" {
			if index+1 >= len(args) || strings.TrimSpace(args[index+1]) == "" {
				return "", false, errors.New("--data-dir requires a directory")
			}
			return args[index+1], true, nil
		}
		if value, ok := strings.CutPrefix(arg, "--data-dir="); ok {
			if strings.TrimSpace(value) == "" {
				return "", false, errors.New("--data-dir requires a directory")
			}
			return value, true, nil
		}
	}
	return "", false, nil
}

func absoluteClientDataDir(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("data directory is empty")
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("data directory must be absolute")
	}
	absolute := filepath.Clean(path)
	if filepath.Dir(absolute) == absolute {
		return "", errors.New("data directory cannot be a drive root")
	}
	return absolute, nil
}

func readClientLocation(path string) (clientLocation, bool, error) {
	var location clientLocation
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return location, false, nil
	}
	if err != nil {
		return location, false, fmt.Errorf("read client data directory configuration: %w", err)
	}
	if err := json.Unmarshal(data, &location); err != nil {
		return location, false, fmt.Errorf("decode client data directory configuration: %w", err)
	}
	if location.Version != clientLocationVersion {
		return location, false, fmt.Errorf("unsupported client data directory configuration version %d", location.Version)
	}
	dataDir, err := absoluteClientDataDir(location.DataDir)
	if err != nil {
		return location, false, fmt.Errorf("validate client data directory configuration: %w", err)
	}
	location.DataDir = dataDir
	return location, true, nil
}

func writeClientLocation(path string, location clientLocation) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(location, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	temp, err := os.CreateTemp(filepath.Dir(path), ".client-location-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempPath)
	}
	if err := temp.Chmod(0600); err != nil {
		cleanup()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return nil
}

func (s *wailsClientStorage) status() wailsClientStorageView {
	return wailsClientStorageView{
		DataDir:      s.dataDir,
		WebviewDir:   s.webviewDir,
		Source:       s.source,
		Configurable: s.configurable,
	}
}

func (s *wailsClientStorage) queueChange(path string) (wailsClientStorageView, error) {
	if !s.configurable {
		return wailsClientStorageView{}, &wailsClientStorageError{http.StatusConflict, "data_directory_overridden"}
	}
	target, err := absoluteClientDataDir(path)
	if err != nil {
		return wailsClientStorageView{}, &wailsClientStorageError{http.StatusBadRequest, "invalid_data_directory"}
	}
	if strings.EqualFold(filepath.Clean(target), filepath.Clean(s.dataDir)) {
		return wailsClientStorageView{}, &wailsClientStorageError{http.StatusBadRequest, "data_directory_unchanged"}
	}
	if pathsOverlap(target, s.dataDir) {
		return wailsClientStorageView{}, &wailsClientStorageError{http.StatusBadRequest, "data_directory_overlap"}
	}
	info, err := os.Stat(target)
	switch {
	case err == nil:
		if !info.IsDir() {
			return wailsClientStorageView{}, &wailsClientStorageError{http.StatusBadRequest, "invalid_data_directory"}
		}
		entries, err := os.ReadDir(target)
		if err != nil {
			return wailsClientStorageView{}, &wailsClientStorageError{http.StatusBadRequest, "data_directory_unavailable"}
		}
		if len(entries) > 0 {
			return wailsClientStorageView{}, &wailsClientStorageError{http.StatusConflict, "data_directory_not_empty"}
		}
	case !errors.Is(err, os.ErrNotExist):
		return wailsClientStorageView{}, &wailsClientStorageError{http.StatusBadRequest, "data_directory_unavailable"}
	}
	if err := checkWritableParent(target); err != nil {
		return wailsClientStorageView{}, &wailsClientStorageError{http.StatusBadRequest, "data_directory_unavailable"}
	}
	migrationID, err := newClientMigrationID()
	if err != nil {
		return wailsClientStorageView{}, err
	}
	pending := clientLocation{Version: clientLocationVersion, DataDir: target, MigrationID: migrationID}
	if err := writeClientLocation(s.pendingPath(), pending); err != nil {
		return wailsClientStorageView{}, err
	}
	view := s.status()
	view.RestartNeeded = true
	return view, nil
}

func pathsOverlap(first, second string) bool {
	return pathContains(first, second) || pathContains(second, first)
}

func pathContains(parent, child string) bool {
	relative, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
	if err != nil || relative == "." || filepath.IsAbs(relative) {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func checkWritableParent(path string) error {
	parent := filepath.Dir(path)
	for {
		info, err := os.Stat(parent)
		if err == nil {
			if !info.IsDir() {
				return errors.New("data directory parent is not a directory")
			}
			probe, err := os.CreateTemp(parent, ".engram-write-check-*")
			if err != nil {
				return err
			}
			name := probe.Name()
			closeErr := probe.Close()
			removeErr := os.Remove(name)
			if closeErr != nil {
				return closeErr
			}
			return removeErr
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		next := filepath.Dir(parent)
		if next == parent {
			return err
		}
		parent = next
	}
}

func newClientMigrationID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

func (s *wailsClientStorage) locationPath() string {
	return filepath.Join(s.bootstrapDir, clientLocationFileName)
}

func (s *wailsClientStorage) pendingPath() string {
	return filepath.Join(s.bootstrapDir, clientPendingFileName)
}

func (s *wailsClientStorage) applyPendingChange() (bool, error) {
	if !s.configurable {
		return false, nil
	}
	pending, exists, err := readClientLocation(s.pendingPath())
	if err != nil {
		return false, fmt.Errorf("read pending client data directory: %w", err)
	}
	if !exists {
		return false, nil
	}
	if pending.MigrationID == "" {
		return false, errors.New("pending client data directory has no migration identifier")
	}
	if _, err := hex.DecodeString(pending.MigrationID); err != nil || len(pending.MigrationID) != 32 {
		return false, errors.New("pending client data directory has an invalid migration identifier")
	}
	if strings.EqualFold(filepath.Clean(pending.DataDir), filepath.Clean(s.dataDir)) {
		if err := os.Remove(s.pendingPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		return false, nil
	}

	markerPath := filepath.Join(pending.DataDir, clientMigrationMarker)
	if marker, err := os.ReadFile(markerPath); err == nil {
		if string(marker) != pending.MigrationID {
			return false, errors.New("target data directory contains a different migration")
		}
		if err := writeClientLocation(s.locationPath(), clientLocation{Version: clientLocationVersion, DataDir: pending.DataDir}); err != nil {
			return false, err
		}
		_ = os.Remove(markerPath)
		_ = os.Remove(s.pendingPath())
		s.dataDir = pending.DataDir
		s.source = clientDataDirSourceFile
		return true, nil
	}

	if info, err := os.Stat(pending.DataDir); err == nil {
		if !info.IsDir() {
			return false, errors.New("target data directory is not a directory")
		}
		entries, err := os.ReadDir(pending.DataDir)
		if err != nil {
			return false, err
		}
		if len(entries) > 0 {
			return false, errors.New("target data directory is not empty")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}

	if _, err := os.Stat(filepath.Join(s.dataDir, "engram.db")); err != nil {
		return false, fmt.Errorf("current client database is unavailable: %w", err)
	}
	if _, err := os.Stat(filepath.Join(s.dataDir, "client.json")); err != nil {
		return false, fmt.Errorf("current client configuration is unavailable: %w", err)
	}
	parent := filepath.Dir(pending.DataDir)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return false, err
	}
	stage := filepath.Join(parent, "."+filepath.Base(pending.DataDir)+".engram-"+pending.MigrationID)
	if err := os.RemoveAll(stage); err != nil {
		return false, err
	}
	if err := copyClientDataTree(s.dataDir, stage); err != nil {
		_ = os.RemoveAll(stage)
		return false, err
	}
	if err := os.WriteFile(filepath.Join(stage, clientMigrationMarker), []byte(pending.MigrationID), 0600); err != nil {
		_ = os.RemoveAll(stage)
		return false, err
	}
	if info, err := os.Stat(pending.DataDir); err == nil && info.IsDir() {
		if err := os.Remove(pending.DataDir); err != nil {
			_ = os.RemoveAll(stage)
			return false, err
		}
	}
	if err := os.Rename(stage, pending.DataDir); err != nil {
		_ = os.RemoveAll(stage)
		return false, err
	}
	if err := writeClientLocation(s.locationPath(), clientLocation{Version: clientLocationVersion, DataDir: pending.DataDir}); err != nil {
		return false, err
	}
	_ = os.Remove(markerPath)
	_ = os.Remove(s.pendingPath())
	s.dataDir = pending.DataDir
	s.source = clientDataDirSourceFile
	return true, nil
}

func copyClientDataTree(source, destination string) error {
	if err := os.MkdirAll(destination, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		sourcePath := filepath.Join(source, entry.Name())
		destinationPath := filepath.Join(destination, entry.Name())
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("client data contains unsupported symbolic link %s", entry.Name())
		}
		if entry.IsDir() {
			if err := copyClientDataTree(sourcePath, destinationPath); err != nil {
				return err
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("client data contains unsupported file %s", entry.Name())
		}
		if err := copyClientDataFile(sourcePath, destinationPath, info.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

func copyClientDataFile(source, destination string, mode os.FileMode) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	syncErr := output.Sync()
	closeErr := output.Close()
	for _, err := range []error{copyErr, syncErr, closeErr} {
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *wailsClientStorage) handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != clientStorageAPIPath {
			next.ServeHTTP(writer, request)
			return
		}
		switch request.Method {
		case http.MethodGet:
			writeClientStorageJSON(writer, http.StatusOK, s.status())
		case http.MethodPost:
			if request.Header.Get("Origin") != "http://wails.localhost" {
				writeClientStorageError(writer, &wailsClientStorageError{http.StatusForbidden, "invalid_origin"})
				return
			}
			mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
			if err != nil || mediaType != "application/json" {
				writeClientStorageError(writer, &wailsClientStorageError{http.StatusBadRequest, "invalid_content_type"})
				return
			}
			request.Body = http.MaxBytesReader(writer, request.Body, 4096)
			var input struct {
				DataDir string `json:"data_dir"`
			}
			decoder := json.NewDecoder(request.Body)
			if err := decoder.Decode(&input); err != nil {
				writeClientStorageError(writer, &wailsClientStorageError{http.StatusBadRequest, "invalid_data_directory"})
				return
			}
			view, err := s.queueChange(input.DataDir)
			if err != nil {
				var storageErr *wailsClientStorageError
				if errors.As(err, &storageErr) {
					writeClientStorageError(writer, storageErr)
				} else {
					writeClientStorageError(writer, &wailsClientStorageError{http.StatusInternalServerError, "storage_unavailable"})
				}
				return
			}
			writeClientStorageJSON(writer, http.StatusOK, view)
		default:
			writer.Header().Set("Allow", "GET, POST")
			writeClientStorageError(writer, &wailsClientStorageError{http.StatusMethodNotAllowed, "method_not_allowed"})
		}
	})
}

func writeClientStorageError(writer http.ResponseWriter, err *wailsClientStorageError) {
	writeClientStorageJSON(writer, err.status, map[string]any{
		"error": map[string]string{"code": err.code},
	})
}

func writeClientStorageJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}
