//go:build wailsclient && windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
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

func runNativeClient() bool {
	storage, err := resolveWailsClientStorage()
	if err != nil {
		panic(fmt.Errorf("resolve client storage: %w", err))
	}
	if _, err := storage.applyPendingChange(); err != nil {
		panic(fmt.Errorf("apply pending client storage change: %w", err))
	}
	port, stop, err := startClient(storage.dataDir)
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
	proxy.ModifyResponse = rewriteWailsContentSecurityPolicy
	// Card and editor frames are sandboxed documents. They communicate with the
	// parent through postMessage and do not use Wails bindings. Injecting the
	// Wails bridge into these documents can abort their module startup inside
	// WebView2, leaving the face permanently in the loading state.
	if err := wails.Run(&options.App{
		Title:       "Engram",
		Width:       1280,
		Height:      900,
		MinWidth:    960,
		MinHeight:   700,
		AssetServer: &assetserver.Options{Handler: storage.handler(proxy)},
		Windows: &windowsoptions.Options{
			WebviewUserDataPath: storage.webviewDir,
			Theme:               windowsoptions.SystemDefault,
			// Explicit caption colours prevent the Windows accent from overriding the app theme.
			CustomTheme: &windowsoptions.ThemeSettings{
				DarkModeTitleBar:           windowsoptions.RGB(9, 9, 11),
				DarkModeTitleBarInactive:   windowsoptions.RGB(9, 9, 11),
				DarkModeTitleText:          windowsoptions.RGB(250, 250, 250),
				DarkModeTitleTextInactive:  windowsoptions.RGB(161, 161, 170),
				DarkModeBorder:             windowsoptions.RGB(39, 39, 42),
				DarkModeBorderInactive:     windowsoptions.RGB(39, 39, 42),
				LightModeTitleBar:          windowsoptions.RGB(248, 250, 252),
				LightModeTitleBarInactive:  windowsoptions.RGB(248, 250, 252),
				LightModeTitleText:         windowsoptions.RGB(15, 23, 42),
				LightModeTitleTextInactive: windowsoptions.RGB(100, 116, 139),
				LightModeBorder:            windowsoptions.RGB(226, 232, 240),
				LightModeBorderInactive:    windowsoptions.RGB(226, 232, 240),
			},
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

// The core derives its CSP origin from the reverse-proxy Host header. Wails
// exposes the response as wails.localhost, so a frame CSP generated with the
// loopback origin would block every module script in WebView2.
func rewriteWailsContentSecurityPolicy(response *http.Response) error {
	policy := response.Header.Get("Content-Security-Policy")
	if policy == "" {
		return nil
	}
	response.Header.Set("Content-Security-Policy", regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+`).ReplaceAllString(policy, "http://wails.localhost"))
	return nil
}

func rewriteWailsOrigin(header http.Header, target *url.URL) {
	if header.Get("Origin") == "http://wails.localhost" {
		header.Set("Origin", target.Scheme+"://"+target.Host)
	}
}

func injectWailsRuntimeIntoFrames(response *http.Response) error {
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/html") {
		return nil
	}
	if !strings.HasPrefix(response.Request.URL.Path, "/card-frame/") && !strings.HasPrefix(response.Request.URL.Path, "/edit-frame/") {
		return nil
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return fmt.Errorf("read native frame response: %w", err)
	}
	if strings.Contains(string(body), "/wails/runtime.js") {
		response.Body = io.NopCloser(strings.NewReader(string(body)))
		response.ContentLength = int64(len(body))
		response.Header.Set("Content-Length", fmt.Sprint(len(body)))
		return nil
	}
	const insertion = `<script src="/wails/ipc.js"></script><script src="/wails/runtime.js"></script>`
	html := strings.Replace(string(body), "<head>", "<head>"+insertion, 1)
	if html == string(body) {
		return errors.New("native frame document has no head element")
	}
	response.Body = io.NopCloser(strings.NewReader(html))
	response.ContentLength = int64(len(html))
	response.Header.Set("Content-Length", fmt.Sprint(len(html)))
	response.Header.Del("Content-Encoding")
	return nil
}
