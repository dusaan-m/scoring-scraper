package web

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/crypto"
	"github.com/go-chi/chi/v5/middleware"
)

const maxRequestBodyBytes = maxUploadBytes + 1<<20

type contextKey uint8

const (
	clientIPKey contextKey = iota
	sessionKey
	csrfTokenKey
)

// ClientIPFromContext returns the client address resolved by RealIP.
func ClientIPFromContext(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPKey).(string)
	return ip
}

// SessionFromContext returns the authenticated session, if one was decrypted.
func SessionFromContext(ctx context.Context) (crypto.SessionPayload, bool) {
	session, ok := ctx.Value(sessionKey).(crypto.SessionPayload)
	return session, ok
}

// CSRFTokenFromContext returns the token associated with the CSRF cookie.
func CSRFTokenFromContext(ctx context.Context) string {
	token, _ := ctx.Value(csrfTokenKey).(string)
	return token
}

// ThemeCookieName stores the user's explicit Light/Dark theme selection.
const ThemeCookieName = "scoring_theme"

// ThemeFromRequest returns the explicit theme preference ("dark" or "light")
// from the scoring_theme cookie, or "" when following system preference.
func ThemeFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	cookie, err := r.Cookie(ThemeCookieName)
	if err != nil {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(cookie.Value)) {
	case "dark":
		return "dark"
	case "light":
		return "light"
	default:
		return ""
	}
}

// RealIP resolves the client address. Proxy headers are ignored unless the
// deployment explicitly trusts its reverse proxy.
func RealIP(trustProxy bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			clientIP := remoteHost(r.RemoteAddr)
			if trustProxy {
				if ip := net.ParseIP(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); ip != nil {
					clientIP = ip.String()
				} else if ip := firstForwardedIP(r.Header.Get("X-Forwarded-For")); ip != "" {
					clientIP = ip
				} else if ip := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Real-IP"))); ip != nil {
					clientIP = ip.String()
				}

				proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
				if proto == "http" || proto == "https" {
					clone := r.Clone(r.Context())
					clone.URL.Scheme = proto
					r = clone
				}
			}

			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientIPKey, clientIP)))
		})
	}
}

func remoteHost(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err == nil {
		return host
	}
	if ip := net.ParseIP(remoteAddr); ip != nil {
		return ip.String()
	}
	return remoteAddr
}

func firstForwardedIP(header string) string {
	first, _, _ := strings.Cut(header, ",")
	if ip := net.ParseIP(strings.TrimSpace(first)); ip != nil {
		return ip.String()
	}
	return ""
}

// RequestLogger logs only request metadata; request headers and bodies are
// deliberately excluded because they may contain credentials.
func RequestLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)

			status := ww.Status()
			if status == 0 {
				status = http.StatusOK
			}
			logger.InfoContext(r.Context(), "http request",
				"request_id", middleware.GetReqID(r.Context()),
				"method", r.Method,
				"path", r.URL.Path,
				"status", status,
				"duration_ms", time.Since(start).Milliseconds(),
				"client_ip", ClientIPFromContext(r.Context()),
			)
		})
	}
}

// SSESafeCompress enables gzip compression except for SSE requests, which
// need an uncompressed streaming response so events can flush promptly.
func SSESafeCompress(level int) func(http.Handler) http.Handler {
	compress := middleware.Compress(level)
	return func(next http.Handler) http.Handler {
		compressed := compress(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") ||
				strings.HasSuffix(r.URL.Path, "/events") {
				next.ServeHTTP(w, r)
				return
			}
			compressed.ServeHTTP(w, r)
		})
	}
}

// SessionMiddleware loads an encrypted session cookie into the request context.
// Invalid and expired cookies are treated as unauthenticated requests.
func SessionMiddleware(sessions *crypto.SessionManager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if sessions != nil {
				if session, err := sessions.ReadSessionCookie(r); err == nil {
					r = r.WithContext(context.WithValue(r.Context(), sessionKey, session))
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// AuthRequired restricts a handler to requests with a valid session.
func AuthRequired(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := SessionFromContext(r.Context()); ok {
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
			return
		}
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
			w.Header().Set("HX-Redirect", "/login")
			http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, "/login", http.StatusFound)
	})
}

// EnsureOwner reports whether the session owner matches the resource owner.
func EnsureOwner(session crypto.SessionPayload, ownerUsername string) bool {
	return strings.EqualFold(strings.TrimSpace(session.Username), strings.TrimSpace(ownerUsername))
}

// RequireOwner denies access when the session does not own the resource.
func RequireOwner(w http.ResponseWriter, session crypto.SessionPayload, ownerUsername string) bool {
	if EnsureOwner(session, ownerUsername) {
		return true
	}
	http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
	return false
}

// SecurityHeaders adds baseline defensive HTTP headers to every response.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		next.ServeHTTP(w, r)
	})
}

// CSRFMiddleware implements a double-submit cookie check and validates any
// supplied Origin or Referer against the request origin and trusted origins.
func CSRFMiddleware(isProd bool, trustedOrigins []string) func(http.Handler) http.Handler {
	allowedOrigins := make([]string, 0, len(trustedOrigins))
	for _, origin := range trustedOrigins {
		if normalized, ok := normalizeOrigin(origin); ok {
			allowedOrigins = append(allowedOrigins, normalized)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if r.MultipartForm != nil {
					_ = r.MultipartForm.RemoveAll()
				}
			}()
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				cookie, err := r.Cookie(crypto.CSRFCookieName)
				token := ""
				if err == nil {
					token = cookie.Value
				}
				if token == "" {
					token, err = crypto.GenerateCSRFToken()
					if err != nil {
						http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
						return
					}
					http.SetCookie(w, &http.Cookie{
						Name:     crypto.CSRFCookieName,
						Value:    token,
						HttpOnly: false,
						Secure:   isProd,
						SameSite: http.SameSiteLaxMode,
						Path:     "/",
					})
				}
				r = r.WithContext(context.WithValue(r.Context(), csrfTokenKey, token))
			case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
				if !validRequestOrigin(r, allowedOrigins) {
					http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
					return
				}
				cookie, err := r.Cookie(crypto.CSRFCookieName)
				if err != nil {
					http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
					return
				}
				provided := r.Header.Get("X-CSRF-Token")
				if provided == "" {
					r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
					contentType := strings.ToLower(r.Header.Get("Content-Type"))
					var parseErr error
					if strings.HasPrefix(contentType, "multipart/form-data") {
						parseErr = r.ParseMultipartForm(maxUploadBytes)
					} else {
						parseErr = r.ParseForm()
					}
					if parseErr != nil {
						var maxBytesErr *http.MaxBytesError
						if errors.As(parseErr, &maxBytesErr) {
							http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
							return
						}
					} else {
						provided = r.FormValue("_csrf")
					}
				}
				if !crypto.ValidateCSRFToken(cookie.Value, provided) {
					http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
					return
				}
				r = r.WithContext(context.WithValue(r.Context(), csrfTokenKey, cookie.Value))
			}
			next.ServeHTTP(w, r)
		})
	}
}

func validRequestOrigin(r *http.Request, trustedOrigins []string) bool {
	candidate := r.Header.Get("Origin")
	if candidate == "" {
		if referer := r.Header.Get("Referer"); referer != "" {
			parsed, err := url.Parse(referer)
			if err != nil {
				return false
			}
			candidate = parsed.Scheme + "://" + parsed.Host
		}
	} else if candidate == "null" {
		return false
	}
	if candidate == "" {
		return true
	}

	normalized, ok := normalizeOrigin(candidate)
	if !ok {
		return false
	}
	if requestOrigin, ok := requestOrigin(r); ok && normalized == requestOrigin {
		return true
	}
	for _, trusted := range trustedOrigins {
		if normalized == trusted {
			return true
		}
	}
	return false
}

func requestOrigin(r *http.Request) (string, bool) {
	scheme := r.URL.Scheme
	if scheme == "" && r.TLS != nil {
		scheme = "https"
	}
	if scheme == "" {
		scheme = "http"
	}
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	return normalizeOrigin(scheme + "://" + r.Host)
}

func normalizeOrigin(value string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" ||
		parsed.User != nil || parsed.Path != "" && parsed.Path != "/" ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return "", false
	}
	port := parsed.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host, true
}
