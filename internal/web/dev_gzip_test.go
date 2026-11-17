package web

import (
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDevGzipNegotiation(t *testing.T) {
	s := newFreshServer(t, nil, func(d *Deps) { d.DevGzip = true })
	js := s.assets.URL("js/pwa.js")
	var css string
	for name := range s.shell.assets {
		if strings.HasPrefix(name, "assets/") && strings.HasSuffix(name, ".css") {
			css = "/" + name
			break
		}
	}
	if css == "" {
		t.Fatal("frontend build has no CSS")
	}
	for _, tc := range []struct {
		name, path, accept, rangeHeader, encoding string
	}{
		{"javascript", js, "gzip", "", "gzip"},
		{"css", css, "gzip", "", "gzip"},
		{"json", "/healthz", "br, gzip;q=0.5", "", "gzip"},
		{"wildcard", "/healthz", "*;q=0.5", "", "gzip"},
		{"identity", "/healthz", "identity", "", ""},
		{"explicit refusal", "/healthz", "*;q=1, GZIP;q=0", "", ""},
		{"range", js, "gzip", "bytes=0-10", ""},
		{"binary", s.assets.URL("icons/icon.svg"), "gzip", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			get := func(accept string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, tc.path, nil)
				req.Header.Set("Accept-Encoding", accept)
				req.Header.Set("Range", tc.rangeHeader)
				rec := httptest.NewRecorder()
				s.Handler().ServeHTTP(rec, req)
				return rec
			}
			rec, plain := get(tc.accept), get("identity")
			if rec.Code != plain.Code || (rec.Code != 200 && rec.Code != 206) {
				t.Fatalf("status = %d, plain = %d", rec.Code, plain.Code)
			}
			if got := rec.Header().Get("Content-Encoding"); got != tc.encoding {
				t.Fatalf("Content-Encoding = %q, want %q", got, tc.encoding)
			}
			if tc.encoding == "gzip" {
				if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") || rec.Header().Get("Content-Length") != "" {
					t.Fatalf("unexpected compressed headers: %v", rec.Header())
				}
				if !strings.Contains(plain.Header().Get("Vary"), "Accept-Encoding") {
					t.Fatal("identity response must also vary by encoding")
				}
				reader, err := gzip.NewReader(rec.Body)
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				decoded, err := io.ReadAll(reader)
				if err != nil || string(decoded) != plain.Body.String() {
					t.Fatalf("decoded body does not match identity: %v", err)
				}
				if _, _, err := mime.ParseMediaType(rec.Header().Get("Content-Type")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
