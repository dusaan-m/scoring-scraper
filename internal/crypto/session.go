package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

const (
	SessionCookieName = "scoring_session"
	CSRFCookieName    = "scoring_csrf"
)

var (
	ErrInvalidSession = errors.New("invalid session")
	ErrSessionExpired = errors.New("session expired")
)

// SessionPayload contains the credentials and validity period for a session.
type SessionPayload struct {
	Username  string
	Password  string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// LogValue redacts the password when a session payload is logged.
func (p SessionPayload) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("username", p.Username),
		slog.String("password", "[REDACTED]"),
		slog.Time("issued_at", p.IssuedAt),
		slog.Time("expires_at", p.ExpiresAt),
	)
}

// SessionManager seals and opens encrypted session payloads.
type SessionManager struct {
	aead   cipher.AEAD
	isProd bool
	now    func() time.Time
}

// NewSessionManager creates a session manager using a key derived from secret.
func NewSessionManager(secret string, isProd bool) (*SessionManager, error) {
	if secret == "" {
		return nil, errors.New("session secret must not be empty")
	}

	key := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("create session cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create session AEAD: %w", err)
	}

	return &SessionManager{
		aead:   aead,
		isProd: isProd,
		now:    time.Now,
	}, nil
}

// Seal JSON-encodes and encrypts payload, returning a URL-safe token.
func (m *SessionManager) Seal(payload SessionPayload) (string, error) {
	plaintext, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal session: %w", err)
	}

	nonce := make([]byte, m.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate session nonce: %w", err)
	}
	sealed := m.aead.Seal(nonce, nonce, plaintext, nil)
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Unseal decrypts a token and rejects malformed, tampered, or expired sessions.
func (m *SessionManager) Unseal(token string) (SessionPayload, error) {
	encoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(encoded) < m.aead.NonceSize()+m.aead.Overhead() {
		return SessionPayload{}, ErrInvalidSession
	}

	nonce, ciphertext := encoded[:m.aead.NonceSize()], encoded[m.aead.NonceSize():]
	plaintext, err := m.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return SessionPayload{}, ErrInvalidSession
	}

	var payload SessionPayload
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return SessionPayload{}, ErrInvalidSession
	}
	if !payload.ExpiresAt.After(m.now()) {
		return SessionPayload{}, ErrSessionExpired
	}
	payload.Username = strings.ToLower(strings.TrimSpace(payload.Username))
	return payload, nil
}

// SetSessionCookie encrypts payload and writes the session cookie.
func (m *SessionManager) SetSessionCookie(w http.ResponseWriter, payload SessionPayload, rememberMe bool) error {
	now := m.now()
	cookie := &http.Cookie{
		Name:     SessionCookieName,
		HttpOnly: true,
		Secure:   m.isProd,
		SameSite: http.SameSiteLaxMode,
		Path:     "/",
	}

	if payload.IssuedAt.IsZero() {
		payload.IssuedAt = now
	}
	if payload.ExpiresAt.IsZero() {
		if rememberMe {
			payload.ExpiresAt = now.Add(30 * 24 * time.Hour)
		} else {
			payload.ExpiresAt = now.Add(24 * time.Hour)
		}
	}
	if rememberMe {
		cookie.MaxAge = 30 * 24 * 60 * 60
	}

	token, err := m.Seal(payload)
	if err != nil {
		return fmt.Errorf("seal session cookie: %w", err)
	}
	cookie.Value = token
	http.SetCookie(w, cookie)
	return nil
}

// ReadSessionCookie reads and decrypts the request's session cookie.
func (m *SessionManager) ReadSessionCookie(r *http.Request) (SessionPayload, error) {
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil {
		return SessionPayload{}, ErrInvalidSession
	}
	return m.Unseal(cookie.Value)
}

// ClearSessionCookie expires the session cookie in the browser.
func (m *SessionManager) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   m.isProd,
		SameSite: http.SameSiteLaxMode,
		Path:     "/",
	})
}

// GenerateCSRFToken returns a cryptographically random URL-safe token.
func GenerateCSRFToken() (string, error) {
	token := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, token); err != nil {
		return "", fmt.Errorf("generate CSRF token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(token), nil
}

// ValidateCSRFToken compares non-empty CSRF tokens in constant time.
func ValidateCSRFToken(cookieToken, providedToken string) bool {
	return cookieToken != "" && providedToken != "" &&
		subtle.ConstantTimeCompare([]byte(cookieToken), []byte(providedToken)) == 1
}
