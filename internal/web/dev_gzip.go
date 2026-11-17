package web

import (
	"compress/gzip"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

// devGzip leaves production reverse proxies in charge of compression unless explicitly enabled.
func devGzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Exclude streams, media, partial responses and session bootstrap secrets.
		path := r.URL.Path
		if r.Method != http.MethodGet || r.Header.Get("Range") != "" ||
			!(strings.HasPrefix(path, "/assets/") || strings.HasPrefix(path, "/static/") ||
				path == "/healthz" || (strings.HasPrefix(path, "/api/v1/") && !strings.HasPrefix(path, "/api/v1/auth/"))) {
			next.ServeHTTP(w, r)
			return
		}
		enc := &devGzipWriter{
			ResponseWriter: w,
			accept:         acceptsGzip(strings.Join(r.Header.Values("Accept-Encoding"), ",")),
		}
		defer enc.close()
		next.ServeHTTP(enc, r)
	})
}

func acceptsGzip(header string) bool {
	wildcard := false
	for _, part := range strings.Split(header, ",") {
		name, params, _ := strings.Cut(part, ";")
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "gzip" && name != "*" {
			continue
		}
		quality := 1.0
		for _, param := range strings.Split(params, ";") {
			key, value, found := strings.Cut(strings.TrimSpace(param), "=")
			if found && strings.EqualFold(strings.TrimSpace(key), "q") {
				quality, _ = strconv.ParseFloat(strings.TrimSpace(value), 64)
			}
		}
		allowed := quality > 0 && quality <= 1
		if name == "gzip" {
			return allowed
		}
		wildcard = allowed
	}
	return wildcard
}

type devGzipWriter struct {
	http.ResponseWriter
	accept bool
	wrote  bool
	gzip   *gzip.Writer
}

func (w *devGzipWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *devGzipWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	if status < 200 {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.wrote = true
	header := w.Header()
	contentType, _, _ := mime.ParseMediaType(header.Get("Content-Type"))
	switch contentType {
	case "application/javascript", "text/javascript", "text/css", "application/json":
		if status == http.StatusOK && header.Get("Content-Encoding") == "" &&
			header.Get("Set-Cookie") == "" && !strings.Contains(strings.ToLower(header.Get("Cache-Control")), "no-transform") {
			header.Add("Vary", "Accept-Encoding")
			if w.accept {
				header.Set("Content-Encoding", "gzip")
				header.Del("Content-Length")
				header.Del("Accept-Ranges")
				// A strong validator for identity bytes must not also validate compressed bytes.
				if tag := header.Get("ETag"); strings.HasPrefix(tag, "\"") {
					header.Set("ETag", "W/"+tag)
				}
				w.gzip = gzip.NewWriter(w.ResponseWriter)
			}
		}
	}
	if status == http.StatusNotModified {
		header.Add("Vary", "Accept-Encoding")
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *devGzipWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		if len(p) > 0 && w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", http.DetectContentType(p))
		}
		w.WriteHeader(http.StatusOK)
	}
	if w.gzip != nil {
		return w.gzip.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

func (w *devGzipWriter) Flush() { _ = w.FlushError() }

func (w *devGzipWriter) FlushError() error {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.gzip != nil {
		if err := w.gzip.Flush(); err != nil {
			return err
		}
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *devGzipWriter) close() {
	if w.gzip != nil {
		_ = w.gzip.Close()
	}
}
