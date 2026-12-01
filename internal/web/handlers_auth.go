package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/dusaan-m/scoring-scraper/internal/crypto"
	"github.com/dusaan-m/scoring-scraper/internal/scraper"
	"github.com/dusaan-m/scoring-scraper/internal/web/views"
)

func (s *server) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	if _, ok := SessionFromContext(r.Context()); ok {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	notice := ""
	if r.URL.Query().Get("logged_out") == "1" {
		notice = "You have been signed out."
	}
	renderTempl(w, r, http.StatusOK, views.LoginPage(views.LoginProps{
		CSRFToken: CSRFTokenFromContext(r.Context()),
		Theme:     ThemeFromRequest(r),
		Notice:    notice,
	}))
}

func (s *server) handleLoginPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderTempl(w, r, http.StatusBadRequest, views.LoginPage(views.LoginProps{
			CSRFToken: CSRFTokenFromContext(r.Context()),
			Theme:     ThemeFromRequest(r),
			Error:     "Invalid form submission.",
		}))
		return
	}

	username := strings.TrimSpace(r.FormValue("username"))
	password := r.FormValue("password")
	rememberMe := parseBoolParam(r.FormValue("remember_me"))

	renderErr := func(status int, msg string) {
		renderTempl(w, r, status, views.LoginPage(views.LoginProps{
			CSRFToken:  CSRFTokenFromContext(r.Context()),
			Theme:      ThemeFromRequest(r),
			Username:   username,
			RememberMe: rememberMe,
			Error:      msg,
		}))
	}

	if username == "" || strings.TrimSpace(password) == "" {
		renderErr(http.StatusUnprocessableEntity, "Please enter both your scoring.rs username and password.")
		return
	}

	client, err := s.clientFactory(username, password)
	if err != nil {
		s.logger.WarnContext(r.Context(), "create scoring client for login failed", "username", username, "error", err)
		renderErr(http.StatusUnprocessableEntity, "Invalid login credentials.")
		return
	}
	if err := client.Login(r.Context()); err != nil {
		if errors.Is(err, scraper.ErrInvalidCredentials) {
			renderErr(http.StatusUnauthorized, "Invalid scoring.rs username or password.")
			return
		}
		s.logger.WarnContext(r.Context(), "scoring.rs login verification failed", "username", username, "error", err)
		renderErr(http.StatusBadGateway, "Unable to verify credentials with scoring.rs right now. Please try again.")
		return
	}

	if s.deps.Sessions == nil {
		renderErr(http.StatusInternalServerError, "Session manager is not configured.")
		return
	}
	payload := crypto.SessionPayload{
		Username: strings.ToLower(username),
		Password: password,
	}
	if err := s.deps.Sessions.SetSessionCookie(w, payload, rememberMe); err != nil {
		s.logger.ErrorContext(r.Context(), "set session cookie failed", "username", payload.Username, "error", err)
		renderErr(http.StatusInternalServerError, "Failed to establish encrypted session.")
		return
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *server) handleLogoutPost(w http.ResponseWriter, r *http.Request) {
	if s.deps.Sessions != nil {
		s.deps.Sessions.ClearSessionCookie(w)
	}
	http.Redirect(w, r, "/login?logged_out=1", http.StatusSeeOther)
}

func parseBoolParam(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "true", "1", "yes", "on":
		return true
	default:
		return false
	}
}
