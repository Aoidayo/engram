package decksync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

var ErrSecondFactor = errors.New("second factor required")
var ErrDeviceCleanup = errors.New("device key cleanup failed")

func serverBase(address string, allowHTTP bool) (string, error) {
	u, e := url.Parse(address)
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !(u.Scheme == "https" || u.Scheme == "http" && allowHTTP) {
		return "", errors.New("invalid connection")
	}
	return strings.TrimRight(u.String(), "/") + "/api/v1", nil
}

// DeviceKey uses an isolated cookie jar and never forwards the password across redirects.
func DeviceKey(ctx context.Context, address string, allowHTTP bool, username, password, code string, validate func(string) error) (string, error) {
	base, e := serverBase(address, allowHTTP)
	if e != nil {
		return "", e
	}
	jar, _ := cookiejar.New(nil)
	client := http.Client{Jar: jar, Timeout: 30 * time.Second, CheckRedirect: transport.CheckRedirect}
	type response struct {
		Token         string `json:"csrf_token"`
		Pending       bool   `json:"requires_totp"`
		Authenticated bool
		Plaintext     string
		Key           struct {
			ID string `json:"id"`
		}
	}
	call := func(ctx context.Context, method, path, csrf string, body any) (response, error) {
		var out response
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				return out, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, &buf)
		if err != nil {
			return out, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		res, err := client.Do(req)
		if err != nil {
			return out, err
		}
		defer res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return out, errors.New("device authorization failed")
		}
		if path == "/auth/logout" || method == http.MethodDelete {
			return out, nil
		}
		err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out)
		return out, err
	}
	session, e := call(ctx, http.MethodGet, "/auth/session", "", nil)
	if e != nil || session.Token == "" {
		return "", errors.New("session unavailable")
	}
	login, e := call(ctx, http.MethodPost, "/auth/login", session.Token, map[string]string{"username": username, "password": password})
	if e != nil {
		return "", e
	}
	if login.Pending {
		if code == "" {
			return "", ErrSecondFactor
		}
		login, e = call(ctx, http.MethodPost, "/auth/totp", session.Token, map[string]string{"code": code})
	}
	if e != nil || !login.Authenticated || login.Token == "" {
		return "", errors.New("authentication failed")
	}
	// Use a short independent context so cancellation cannot prevent revocation or logout.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = call(cleanup, http.MethodPost, "/auth/logout", login.Token, struct{}{})
	}()
	key, e := call(ctx, http.MethodPost, "/keys", login.Token, map[string]any{"name": "Engram Desktop", "scopes": []string{"read", "write", "review"}})
	if e != nil || key.Plaintext == "" || !idPattern.MatchString(key.Key.ID) {
		return "", errors.New("device key unavailable")
	}
	if validate != nil {
		if e = validate(key.Plaintext); e != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, revokeErr := call(cleanup, http.MethodDelete, "/keys/"+key.Key.ID, login.Token, nil); revokeErr != nil {
				return "", ErrDeviceCleanup
			}
			return "", e
		}
	}
	return key.Plaintext, nil
}
