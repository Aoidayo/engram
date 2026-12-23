//go:build wailsclient && windows

package main

import (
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

func TestWailsFrameRedirectsToLocalCore(t *testing.T) {
	target := &url.URL{Scheme: "http", Host: "localhost:41234"}
	handler := wailsFrameRedirects(target, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/card-frame/dev", http.StatusTemporaryRedirect},
		{"/edit-frame/b1-demo?blocks=1", http.StatusTemporaryRedirect},
		{"/decks", http.StatusNoContent},
		{"/api/v1/notes", http.StatusNoContent},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, wailsOrigin+tc.path, nil))
		if rec.Code != tc.want {
			t.Fatalf("%s: status %d, want %d", tc.path, rec.Code, tc.want)
		}
		if tc.want == http.StatusTemporaryRedirect && rec.Header().Get("Location") != target.String()+tc.path {
			t.Fatalf("%s: unexpected Location %q", tc.path, rec.Header().Get("Location"))
		}
	}
}

func TestWailsPolicyOnlyAllowsLoopbackInFrameSource(t *testing.T) {
	target := &url.URL{Scheme: "http", Host: "localhost:41234"}
	header := http.Header{"Content-Security-Policy": {"script-src 'self'; frame-src 'self'; connect-src 'self';"}}
	rewriteWailsContentSecurityPolicy(header, target)
	policy := header.Get("Content-Security-Policy")
	if !strings.Contains(policy, "frame-src 'self' "+target.String()+";") || strings.Count(policy, target.String()) != 1 {
		t.Fatalf("unexpected shell policy: %s", policy)
	}
}
