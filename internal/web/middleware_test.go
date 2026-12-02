package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/crypto"
)

func TestRealIP(t *testing.T) {
	tests := []struct {
		name       string
		trustProxy bool
		headers    map[string]string
		want       string
	}{
		{
			name: "Cloudflare client IP preferred", trustProxy: true,
			headers: map[string]string{"CF-Connecting-IP": "203.0.113.8", "X-Forwarded-For": "198.51.100.4"},
			want:    "203.0.113.8",
		},
		{
			name: "first forwarded IP", trustProxy: true,
			headers: map[string]string{"X-Forwarded-For": "198.51.100.4, 192.0.2.7"},
			want:    "198.51.100.4",
		},
		{
			name: "untrusted proxy headers ignored", trustProxy: false,
			headers: map[string]string{"CF-Connecting-IP": "203.0.113.8", "X-Forwarded-For": "198.51.100.4"},
			want:    "192.0.2.10",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			handler := RealIP(tt.trustProxy)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got = ClientIPFromContext(r.Context())
			}))
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.RemoteAddr = "192.0.2.10:12345"
			for key, value := range tt.headers {
				request.Header.Set(key, value)
			}
			handler.ServeHTTP(httptest.NewRecorder(), request)
			if got != tt.want {
				t.Errorf("ClientIPFromContext() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRequestLoggerLogsOnlyRequestMetadata(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&output, nil))
	handler := RealIP(false)(RequestLogger(logger)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	request := httptest.NewRequest(http.MethodGet, "/private", nil)
	request.RemoteAddr = "192.0.2.3:1234"
	request.Header.Set("Authorization", "Bearer secret-authorization")
	request.AddCookie(&http.Cookie{Name: "credential", Value: "secret-cookie"})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	logLine := output.String()
	for _, expected := range []string{`method=GET`, `path=/private`, `status=200`, `client_ip=192.0.2.3`} {
		if !strings.Contains(logLine, expected) {
			t.Errorf("log %q does not contain %q", logLine, expected)
		}
	}
	for _, secret := range []string{"secret-authorization", "secret-cookie", "password"} {
		if strings.Contains(logLine, secret) {
			t.Errorf("request log exposed %q: %s", secret, logLine)
		}
	}
}

func TestAuthRequired(t *testing.T) {
	manager := webTestSessionManager(t)
	tests := []struct {
		name         string
		path         string
		hx           bool
		withSession  bool
		wantStatus   int
		wantRedirect string
	}{
		{name: "browser redirects", path: "/account", wantStatus: http.StatusFound, wantRedirect: "/login"},
		{name: "API unauthorized", path: "/api/account", wantStatus: http.StatusUnauthorized},
		{name: "HTMX unauthorized", path: "/account", hx: true, wantStatus: http.StatusUnauthorized},
		{name: "valid session", path: "/account", withSession: true, wantStatus: http.StatusOK},
	}

	protected := AuthRequired(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	handler := SessionMiddleware(manager)(protected)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if tt.hx {
				request.Header.Set("HX-Request", "true")
			}
			if tt.withSession {
				token, err := manager.Seal(crypto.SessionPayload{
					Username: "alice", ExpiresAt: time.Now().Add(time.Hour),
				})
				if err != nil {
					t.Fatal(err)
				}
				request.AddCookie(&http.Cookie{Name: crypto.SessionCookieName, Value: token})
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, tt.wantStatus)
			}
			if tt.wantRedirect != "" && recorder.Header().Get("Location") != tt.wantRedirect {
				t.Errorf("Location = %q, want %q", recorder.Header().Get("Location"), tt.wantRedirect)
			}
			if tt.hx && recorder.Header().Get("HX-Redirect") != "/login" {
				t.Errorf("HX-Redirect = %q, want /login", recorder.Header().Get("HX-Redirect"))
			}
		})
	}
}

func TestCSRFMiddleware(t *testing.T) {
	const trustedOrigin = "https://scoring.milivojevic.tech"
	var safeContextToken string
	handler := CSRFMiddleware(false, []string{trustedOrigin})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			safeContextToken = CSRFTokenFromContext(r.Context())
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	safeRequest := httptest.NewRequest(http.MethodGet, "http://app.example/", nil)
	safeResponse := httptest.NewRecorder()
	handler.ServeHTTP(safeResponse, safeRequest)
	if safeResponse.Code != http.StatusNoContent {
		t.Fatalf("safe request status = %d, want 204", safeResponse.Code)
	}
	csrfCookie := responseCookie(t, safeResponse, crypto.CSRFCookieName)
	if safeContextToken != csrfCookie.Value {
		t.Fatalf("context token = %q, cookie token = %q", safeContextToken, csrfCookie.Value)
	}
	if csrfCookie.HttpOnly || csrfCookie.Secure || csrfCookie.SameSite != http.SameSiteLaxMode || csrfCookie.Path != "/" {
		t.Errorf("CSRF cookie flags = %+v", csrfCookie)
	}
	tests := []struct {
		name       string
		token      string
		origin     string
		form       bool
		wantStatus int
	}{
		{name: "missing token", token: "", origin: trustedOrigin, wantStatus: http.StatusForbidden},
		{name: "wrong token", token: "wrong", origin: trustedOrigin, wantStatus: http.StatusForbidden},
		{name: "untrusted origin", token: "known-token", origin: "https://attacker.example", wantStatus: http.StatusForbidden},
		{name: "header token and trusted origin", token: "known-token", origin: trustedOrigin, wantStatus: http.StatusNoContent},
		{name: "form token and trusted origin", token: "known-token", origin: trustedOrigin, form: true, wantStatus: http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "http://app.example/submit", nil)
			if tt.form {
				request = httptest.NewRequest(http.MethodPost, "http://app.example/submit", strings.NewReader("_csrf="+tt.token))
				request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			request.Header.Set("Origin", tt.origin)
			request.AddCookie(&http.Cookie{Name: crypto.CSRFCookieName, Value: "known-token"})
			if !tt.form && tt.token != "" {
				request.Header.Set("X-CSRF-Token", tt.token)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, tt.wantStatus)
			}
		})
	}
}

func TestCSRFMiddlewareRequestOrigin(t *testing.T) {
	handler := RealIP(false)(CSRFMiddleware(false, nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	tests := []struct {
		name       string
		origin     string
		forwarded  string
		wantStatus int
	}{
		{name: "same-origin HTTP request", origin: "http://localhost:8080", wantStatus: http.StatusNoContent},
		{name: "untrusted forwarded proto ignored", origin: "https://localhost:8080", forwarded: "https", wantStatus: http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/submit", nil)
			request.Host = "localhost:8080"
			request.Header.Set("Origin", tt.origin)
			if tt.forwarded != "" {
				request.Header.Set("X-Forwarded-Proto", tt.forwarded)
			}
			request.AddCookie(&http.Cookie{Name: crypto.CSRFCookieName, Value: "known-token"})
			request.Header.Set("X-CSRF-Token", "known-token")

			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, tt.wantStatus)
			}
		})
	}
}

func TestSSESafeCompress(t *testing.T) {
	handler := SSESafeCompress(5)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "text/plain")
		}
		_, _ = io.WriteString(w, "response body")
	}))
	tests := []struct {
		name     string
		path     string
		accept   string
		wantGzip bool
	}{
		{name: "normal response compressed", path: "/", wantGzip: true},
		{name: "SSE accept skips compression", path: "/", accept: "text/event-stream", wantGzip: false},
		{name: "events path skips compression", path: "/api/jobs/1/events", wantGzip: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, tt.path, nil)
			request.Header.Set("Accept-Encoding", "gzip")
			if tt.accept != "" {
				request.Header.Set("Accept", tt.accept)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			isGzip := recorder.Header().Get("Content-Encoding") == "gzip"
			if isGzip != tt.wantGzip {
				t.Fatalf("Content-Encoding = %q, want gzip=%t", recorder.Header().Get("Content-Encoding"), tt.wantGzip)
			}
			if isGzip {
				reader, err := gzip.NewReader(bytes.NewReader(recorder.Body.Bytes()))
				if err != nil {
					t.Fatalf("gzip.NewReader() error = %v", err)
				}
				defer reader.Close()
				decoded, err := io.ReadAll(reader)
				if err != nil || string(decoded) != "response body" {
					t.Fatalf("decoded body = %q, error = %v", decoded, err)
				}
			}
		})
	}
}

func webTestSessionManager(t *testing.T) *crypto.SessionManager {
	t.Helper()
	manager, err := crypto.NewSessionManager("test-session-secret", false)
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func responseCookie(t *testing.T, recorder *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	t.Fatalf("response did not set cookie %q", name)
	return nil
}

func TestCSRFMiddlewareMultipartAndContextOnPost(t *testing.T) {
	var postContextToken string
	handler := CSRFMiddleware(false, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		postContextToken = CSRFTokenFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("_csrf", "known-token"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", "test.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, "MB\n00006666\n"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "http://localhost:8080/upload", &body)
	req.Host = "localhost:8080"
	req.Header.Set("Origin", "http://localhost:8080")
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.AddCookie(&http.Cookie{Name: crypto.CSRFCookieName, Value: "known-token"})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("multipart CSRF status = %d, want 200", rec.Code)
	}
	if postContextToken != "known-token" {
		t.Fatalf("CSRFTokenFromContext on POST = %q, want %q", postContextToken, "known-token")
	}

	// Missing multipart token must still be rejected.
	var badBody bytes.Buffer
	badWriter := multipart.NewWriter(&badBody)
	if err := badWriter.WriteField("_csrf", "wrong"); err != nil {
		t.Fatal(err)
	}
	_ = badWriter.Close()
	badReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/upload", &badBody)
	badReq.Host = "localhost:8080"
	badReq.Header.Set("Origin", "http://localhost:8080")
	badReq.Header.Set("Content-Type", badWriter.FormDataContentType())
	badReq.AddCookie(&http.Cookie{Name: crypto.CSRFCookieName, Value: "known-token"})

	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("invalid multipart CSRF status = %d, want 403", badRec.Code)
	}
}

func TestThemeFromRequest(t *testing.T) {
	if got := ThemeFromRequest(nil); got != "" {
		t.Errorf("ThemeFromRequest(nil) = %q, want empty", got)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := ThemeFromRequest(req); got != "" {
		t.Errorf("ThemeFromRequest(no cookie) = %q, want empty", got)
	}
	req.AddCookie(&http.Cookie{Name: ThemeCookieName, Value: "DARK"})
	if got := ThemeFromRequest(req); got != "dark" {
		t.Errorf("ThemeFromRequest(DARK) = %q, want dark", got)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.AddCookie(&http.Cookie{Name: ThemeCookieName, Value: "light"})
	if got := ThemeFromRequest(req2); got != "light" {
		t.Errorf("ThemeFromRequest(light) = %q, want light", got)
	}
}

func TestSecurityHeaders(t *testing.T) {
	handler := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "strict-origin-when-cross-origin",
		"Permissions-Policy":     "geolocation=(), microphone=(), camera=()",
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("header %s = %q, want %q", k, got, v)
		}
	}
}

func TestCSRFMiddlewareRejectsOversizedBody(t *testing.T) {
	handler := CSRFMiddleware(false, nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	oversized := bytes.NewReader(bytes.Repeat([]byte("a"), maxRequestBodyBytes+1024))
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8080/submit", oversized)
	req.Host = "localhost:8080"
	req.Header.Set("Origin", "http://localhost:8080")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: crypto.CSRFCookieName, Value: "known-token"})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want %d", rec.Code, http.StatusRequestEntityTooLarge)
	}
}
