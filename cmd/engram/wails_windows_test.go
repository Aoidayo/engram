//go:build wailsclient && windows

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestWailsProxyRewritesNativeOrigin(t *testing.T) {
	target := &url.URL{Scheme: "http", Host: "127.0.0.1:41234"}
	request := httptest.NewRequest(http.MethodPost, "http://wails.localhost/api/v1/client/sync", nil)
	request.Header.Set("Origin", "http://wails.localhost")
	rewriteWailsOrigin(request.Header, target)

	if got, want := request.Header.Get("Origin"), "http://"+target.Host; got != want {
		t.Errorf("Origin = %q, want %q", got, want)
	}
}

func TestWailsProxyKeepsForeignOrigin(t *testing.T) {
	target := &url.URL{Scheme: "http", Host: "127.0.0.1:41234"}
	request := httptest.NewRequest(http.MethodPost, "http://wails.localhost/api/v1/client/sync", nil)
	request.Header.Set("Origin", "https://example.org")
	rewriteWailsOrigin(request.Header, target)

	if got, want := request.Header.Get("Origin"), "https://example.org"; got != want {
		t.Errorf("Origin = %q, want %q", got, want)
	}
}

func TestWailsProxyInjectsRuntimeIntoNativeFrames(t *testing.T) {
	response := httptest.NewRecorder()
	response.Header().Set("Content-Type", "text/html; charset=utf-8")
	response.WriteHeader(http.StatusOK)
	_, _ = response.Write([]byte("<!doctype html><html><head><title>Frame</title></head><body></body></html>"))
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:41234/card-frame/dev", nil)
	result := response.Result()
	result.Request = request

	if err := injectWailsRuntimeIntoFrames(result); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(result.Body)
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	ipc := strings.Index(html, `<script src="/wails/ipc.js"></script>`)
	runtime := strings.Index(html, `<script src="/wails/runtime.js"></script>`)
	if ipc < 0 || runtime < 0 || ipc >= runtime {
		t.Fatalf("native frame is missing the Wails runtime bridge: %s", html)
	}
}

func TestWailsProxyLeavesOrdinaryHTMLAlone(t *testing.T) {
	response := httptest.NewRecorder()
	response.Header().Set("Content-Type", "text/html; charset=utf-8")
	response.WriteHeader(http.StatusOK)
	_, _ = response.Write([]byte("<!doctype html><html><head></head><body></body></html>"))
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:41234/", nil)
	result := response.Result()
	result.Request = request

	if err := injectWailsRuntimeIntoFrames(result); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(result.Body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "/wails/runtime.js") {
		t.Fatalf("ordinary HTML received the frame runtime: %s", body)
	}
}
