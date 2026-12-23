//go:build wailsclient && windows

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	windowsoptions "github.com/wailsapp/wails/v2/pkg/options/windows"
)

const wailsOrigin = "http://wails.localhost"

func runNativeClient() bool {
	storage, err := resolveWailsClientStorage()
	if err != nil {
		panic(fmt.Errorf("resolve client storage: %w", err))
	}
	if _, err := storage.applyPendingChange(); err != nil {
		panic(fmt.Errorf("apply pending client storage change: %w", err))
	}
	port, stop, err := startClientWithFrameParent(storage.dataDir, wailsOrigin)
	if err != nil {
		panic(fmt.Errorf("start local Engram core: %w", err))
	}
	var stopOnce sync.Once
	stopClient := func() {
		stopOnce.Do(stop)
	}
	target, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	if err != nil {
		stopClient()
		panic(fmt.Errorf("build local Engram URL: %w", err))
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	director := proxy.Director
	proxy.Director = func(request *http.Request) {
		director(request)
		rewriteWailsOrigin(request.Header, target)
		request.Host = target.Host
	}
	proxy.ModifyResponse = func(response *http.Response) error {
		rewriteWailsContentSecurityPolicy(response.Header, target)
		return nil
	}
	if err := wails.Run(&options.App{
		Title:       "Engram",
		Width:       1280,
		Height:      900,
		MinWidth:    480,
		MinHeight:   700,
		AssetServer: &assetserver.Options{Handler: storage.handler(wailsFrameRedirects(target, proxy))},
		Windows: &windowsoptions.Options{
			WebviewUserDataPath: storage.webviewDir,
			Theme:               windowsoptions.SystemDefault,
		},
		OnShutdown: func(_ context.Context) { stopClient() },
	}); err != nil {
		stopClient()
		panic(fmt.Errorf("run Wails client: %w", err))
	}
	stopClient()
	changed, err := storage.applyPendingChange()
	if err != nil {
		panic(fmt.Errorf("finish client storage change: %w", err))
	}
	if changed {
		executable, err := os.Executable()
		if err != nil {
			panic(fmt.Errorf("resolve client executable for restart: %w", err))
		}
		command := exec.Command(executable)
		command.Dir = filepath.Dir(executable)
		if err := command.Start(); err != nil {
			panic(fmt.Errorf("restart client after storage change: %w", err))
		}
	}
	return true
}

// The shell runs on Wails' virtual origin. Only its frame-src directive needs
// to retain access to the loopback server.
func rewriteWailsContentSecurityPolicy(header http.Header, target *url.URL) {
	policy := header.Get("Content-Security-Policy")
	if policy == "" {
		return
	}
	policy = regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+`).ReplaceAllString(policy, wailsOrigin)
	policy = strings.Replace(policy, "frame-src 'self';", "frame-src 'self' "+target.String()+";", 1)
	header.Set("Content-Security-Policy", policy)
}

func rewriteWailsOrigin(header http.Header, target *url.URL) {
	if header.Get("Origin") == wailsOrigin {
		header.Set("Origin", target.Scheme+"://"+target.Host)
	}
}

func wailsFrameRedirects(target *url.URL, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if r.Method != http.MethodGet || !(strings.HasPrefix(path, "/card-frame/") || strings.HasPrefix(path, "/edit-frame/")) {
			next.ServeHTTP(w, r)
			return
		}
		// The Wails resource filter misses subresources requested by isolated frames.
		// On the loopback origin WebView2 fetches these resources directly.
		destination := url.URL{Scheme: target.Scheme, Host: target.Host, Path: path, RawQuery: r.URL.RawQuery}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, destination.String(), http.StatusTemporaryRedirect)
	})
}
