//go:build engramclient && cgo

package main

/*
#include <stdint.h>

*/
import "C"

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"git.nite07.com/nite/engram/internal/api"
	"git.nite07.com/nite/engram/internal/config"
	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/store"
)

// The native shell owns this instance. The server is in-process, never a child
// executable, and binds only to a private loopback address.
var clientMu sync.Mutex
var clientStop func()

type clientConfig struct {
	Port          int
	SessionSecret string
	EncryptionKey string
}

func readClientConfig(dir string) (clientConfig, net.Listener, error) {
	var cfg clientConfig
	path := filepath.Join(dir, "client.json")
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return cfg, nil, err
		}
		if cfg.Port < 1024 || cfg.Port > 65535 || cfg.SessionSecret == "" || cfg.EncryptionKey == "" {
			return cfg, nil, errors.New("invalid client configuration")
		}
		ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", cfg.Port))
		return cfg, ln, err
	}
	if !errors.Is(err, os.ErrNotExist) {
		return cfg, nil, err
	}
	// Never silently replace keys if the database already exists.
	if _, err := os.Stat(filepath.Join(dir, "engram.db")); !errors.Is(err, os.ErrNotExist) {
		return cfg, nil, errors.New("client configuration missing for existing database")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return cfg, nil, err
	}
	cfg.Port = ln.Addr().(*net.TCPAddr).Port
	key := func() string { var b [32]byte; rand.Read(b[:]); return base64.StdEncoding.EncodeToString(b[:]) }
	cfg.SessionSecret, cfg.EncryptionKey = key(), key()
	data, err = json.Marshal(cfg)
	if err == nil {
		var f *os.File
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			_, err = f.Write(data)
			closeErr := f.Close()
			if err == nil {
				err = closeErr
			}
		}
	}
	if err != nil {
		ln.Close()
		return cfg, nil, err
	}
	return cfg, ln, nil
}

func startClient(dir string) (int, func(), error) {
	if !filepath.IsAbs(dir) {
		return 0, nil, errors.New("client data path must be absolute")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return 0, nil, err
	}
	cfg, ln, err := readClientConfig(dir)
	if err != nil {
		return 0, nil, err
	}
	success := false
	defer func() {
		if !success {
			ln.Close()
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		if !success {
			cancel()
		}
	}()
	db, err := store.Open("sqlite", filepath.Join(dir, "engram.db"))
	if err != nil {
		return 0, nil, err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return 0, nil, err
	}
	defer func() {
		if !success {
			sqlDB.Close()
		}
	}()
	if _, err = store.Sync(ctx, db, store.BuiltinMigrations); err != nil {
		return 0, nil, err
	}
	if err = db.AutoMigrate(&decksync.Answer{}); err != nil {
		return 0, nil, err
	}
	addr := ln.Addr().String()
	vars := map[string]string{
		"DB_DRIVER": "sqlite", "DB_DSN": filepath.Join(dir, "engram.db"),
		"SESSION_SECRET": cfg.SessionSecret, "ENCRYPTION_KEY": cfg.EncryptionKey,
		"MEDIA_DIR": filepath.Join(dir, "media"), "BASE_URL": "http://" + addr, "HTTP_ADDR": addr,
		"OPTIMIZER_PATH": filepath.Join(dir, "optimizer-not-bundled"),
	}
	// Do not inherit server environment variables or its database overrides.
	// Local display settings remain in the separate client database.
	settings, err := store.LoadSettings(ctx, db)
	if err != nil {
		return 0, nil, err
	}
	for _, k := range []string{"trusted_proxies", "optimizer_path"} {
		delete(settings, k)
	}
	conf, err := config.Load(func(k string) (string, bool) { v, ok := vars[k]; return v, ok }, settings)
	if err != nil {
		return 0, nil, err
	}
	srv, err := newWebServer(ctx, conf, db, newLogger())
	if err != nil {
		return 0, nil, err
	}
	if err = srv.EnableClientSync(decksync.Client{DB: db, Media: filepath.Join(dir, "media")}, dir); err != nil {
		return 0, nil, err
	}
	httpSrv := &http.Server{ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Reject DNS rebinding and foreign Host headers. Existing session and CSRF
		// checks in the web server still apply to local requests.
		if r.Host != addr {
			http.Error(w, "Invalid host", http.StatusForbidden)
			return
		}
		srv.Handler().ServeHTTP(w, r.WithContext(api.WithOfflineReviews(r.Context())))
	})}
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			newLogger().Error("local server failed", "error", err)
		}
	}()

	success = true
	return cfg.Port, func() {
		cancel()
		shutdown, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		if err := httpSrv.Shutdown(shutdown); err != nil {
			httpSrv.Close()
		}
		srv.StopJobs()
		sqlDB.Close()
	}, nil
}

//export EngramClientStart
func EngramClientStart(dir *C.char) C.int {
	clientMu.Lock()
	defer clientMu.Unlock()
	if clientStop != nil {
		return -1
	}
	port, stop, err := startClient(C.GoString(dir))
	if err != nil {
		newLogger().Error("client startup failed", "error", err)
		return -1
	}
	clientStop = stop
	newLogger().Info("client ready", "port", strconv.Itoa(port))
	return C.int(port)
}

//export EngramClientStop
func EngramClientStop() {
	clientMu.Lock()
	defer clientMu.Unlock()
	if clientStop != nil {
		clientStop()
		clientStop = nil
	}
}
