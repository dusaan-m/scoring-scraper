package crypto

import (
	"bytes"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSessionSealUnsealRoundTripNormalizesUsername(t *testing.T) {
	manager := newTestSessionManager(t, "test-secret", false)
	payload := testSessionPayload(time.Now().Add(time.Hour))
	payload.Username = "  MiXeD.User  "

	token, err := manager.Seal(payload)
	if err != nil {
		t.Fatalf("Seal() error = %v", err)
	}
	got, err := manager.Unseal(token)
	if err != nil {
		t.Fatalf("Unseal() error = %v", err)
	}
	if got.Username != "mixed.user" {
		t.Errorf("Username = %q, want mixed.user", got.Username)
	}
	if got.Password != payload.Password || got.Email != payload.Email {
		t.Errorf("Unseal() lost session fields: %+v", got)
	}
}

func TestUnsealRejectsTamperedAndInvalidTokens(t *testing.T) {
	manager := newTestSessionManager(t, "test-secret", false)
	payload := testSessionPayload(time.Now().Add(time.Hour))
	token, err := manager.Seal(payload)
	if err != nil {
		t.Fatalf("Seal() error = %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		t.Fatalf("decode sealed token: %v", err)
	}

	tamperedCiphertext := append([]byte(nil), raw...)
	tamperedCiphertext[len(tamperedCiphertext)-1] ^= 0x01
	tamperedNonce := append([]byte(nil), raw...)
	tamperedNonce[0] ^= 0x01

	wrongKey := newTestSessionManager(t, "another-secret", false)
	tests := []struct {
		name    string
		manager *SessionManager
		token   string
	}{
		{"tampered ciphertext", manager, base64.RawURLEncoding.EncodeToString(tamperedCiphertext)},
		{"tampered nonce", manager, base64.RawURLEncoding.EncodeToString(tamperedNonce)},
		{"truncated token", manager, base64.RawURLEncoding.EncodeToString(raw[:manager.aead.NonceSize()-1])},
		{"wrong key", wrongKey, token},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.manager.Unseal(tt.token); !errors.Is(err, ErrInvalidSession) {
				t.Errorf("Unseal() error = %v, want ErrInvalidSession", err)
			}
		})
	}
}

func TestUnsealRejectsExpiredSession(t *testing.T) {
	now := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	manager := newTestSessionManager(t, "test-secret", false)
	manager.now = func() time.Time { return now }
	token, err := manager.Seal(testSessionPayload(now))
	if err != nil {
		t.Fatalf("Seal() error = %v", err)
	}
	if _, err := manager.Unseal(token); !errors.Is(err, ErrSessionExpired) {
		t.Errorf("Unseal() error = %v, want ErrSessionExpired", err)
	}
}

func TestSessionCookies(t *testing.T) {
	now := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name        string
		rememberMe  bool
		production  bool
		wantMaxAge  int
		wantExpires time.Duration
	}{
		{"browser cookie in development", false, false, 0, 24 * time.Hour},
		{"persistent cookie in production", true, true, 30 * 24 * 60 * 60, 30 * 24 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager := newTestSessionManager(t, "test-secret", tc.production)
			manager.now = func() time.Time { return now }

			recorder := httptest.NewRecorder()
			payload := testSessionPayload(time.Time{})
			if err := manager.SetSessionCookie(recorder, payload, tc.rememberMe); err != nil {
				t.Fatalf("SetSessionCookie() error = %v", err)
			}
			cookie := responseCookie(t, recorder, SessionCookieName)
			assertSessionCookieFlags(t, cookie, tc.production)
			if cookie.MaxAge != tc.wantMaxAge {
				t.Errorf("MaxAge = %d, want %d", cookie.MaxAge, tc.wantMaxAge)
			}
			if !tc.rememberMe && !cookie.Expires.IsZero() {
				t.Errorf("session cookie Expires = %v, want zero", cookie.Expires)
			}

			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.AddCookie(cookie)
			got, err := manager.ReadSessionCookie(request)
			if err != nil {
				t.Fatalf("ReadSessionCookie() error = %v", err)
			}
			wantExpiry := now.Add(tc.wantExpires)
			if !got.ExpiresAt.Equal(wantExpiry) {
				t.Errorf("payload ExpiresAt = %v, want %v", got.ExpiresAt, wantExpiry)
			}

			clearRecorder := httptest.NewRecorder()
			manager.ClearSessionCookie(clearRecorder)
			clearCookie := responseCookie(t, clearRecorder, SessionCookieName)
			assertSessionCookieFlags(t, clearCookie, tc.production)
			if clearCookie.MaxAge != -1 {
				t.Errorf("clear cookie MaxAge = %d, want -1", clearCookie.MaxAge)
			}
		})
	}
}

func TestSessionCookieRejectsExpiredPayload(t *testing.T) {
	manager := newTestSessionManager(t, "test-secret", false)
	manager.now = func() time.Time { return time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) }
	recorder := httptest.NewRecorder()
	payload := testSessionPayload(manager.now().Add(-time.Second))
	if err := manager.SetSessionCookie(recorder, payload, false); err != nil {
		t.Fatalf("SetSessionCookie() error = %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(responseCookie(t, recorder, SessionCookieName))
	if _, err := manager.ReadSessionCookie(request); !errors.Is(err, ErrSessionExpired) {
		t.Errorf("ReadSessionCookie() error = %v, want ErrSessionExpired", err)
	}
}

func TestGenerateAndValidateCSRFToken(t *testing.T) {
	first, err := GenerateCSRFToken()
	if err != nil {
		t.Fatalf("GenerateCSRFToken() error = %v", err)
	}
	second, err := GenerateCSRFToken()
	if err != nil {
		t.Fatalf("GenerateCSRFToken() error = %v", err)
	}
	if first == second {
		t.Fatal("GenerateCSRFToken() returned duplicate tokens")
	}
	if !ValidateCSRFToken(first, first) {
		t.Error("ValidateCSRFToken() rejected matching tokens")
	}
	if ValidateCSRFToken(first, second) {
		t.Error("ValidateCSRFToken() accepted mismatched tokens")
	}
	if ValidateCSRFToken("", "") || ValidateCSRFToken(first, "") || ValidateCSRFToken("", first) {
		t.Error("ValidateCSRFToken() accepted an empty token")
	}
}

func TestSessionPayloadLogValueRedactsPassword(t *testing.T) {
	payload := testSessionPayload(time.Now().Add(time.Hour))
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	logger.Info("session", "payload", payload)

	if strings.Contains(output.String(), payload.Password) {
		t.Fatalf("slog output exposed password: %s", output.String())
	}
	if !strings.Contains(output.String(), "[REDACTED]") {
		t.Errorf("slog output did not redact password: %s", output.String())
	}
}

func TestNewSessionManagerRejectsEmptySecret(t *testing.T) {
	if _, err := NewSessionManager("", false); err == nil {
		t.Fatal("NewSessionManager() accepted an empty secret")
	}
}

func newTestSessionManager(t *testing.T, secret string, isProd bool) *SessionManager {
	t.Helper()
	manager, err := NewSessionManager(secret, isProd)
	if err != nil {
		t.Fatalf("NewSessionManager() error = %v", err)
	}
	return manager
}

func testSessionPayload(expiresAt time.Time) SessionPayload {
	return SessionPayload{
		Username:  "test.user",
		Password:  "test-password",
		Email:     "test@example.com",
		IssuedAt:  time.Now(),
		ExpiresAt: expiresAt,
	}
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

func assertSessionCookieFlags(t *testing.T, cookie *http.Cookie, production bool) {
	t.Helper()
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Secure != production || cookie.Path != "/" {
		t.Errorf("cookie flags = HttpOnly:%t SameSite:%v Secure:%t Path:%q", cookie.HttpOnly, cookie.SameSite, cookie.Secure, cookie.Path)
	}
}
