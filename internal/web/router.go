package web

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/dusaan-m/scoring-scraper/internal/config"
	"github.com/dusaan-m/scoring-scraper/internal/crypto"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/worker"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

type Dependencies struct {
	Config   config.Config
	Logger   *slog.Logger
	Store    *store.Store
	Sessions *crypto.SessionManager
	Hub      *worker.Hub
	Manager  *worker.Manager
}

func NewRouter(deps Dependencies) http.Handler {
	router := chi.NewRouter()
	router.Use(
		middleware.RequestID,
		RealIP(deps.Config.TrustProxy),
		RequestLogger(deps.Logger),
		middleware.Recoverer,
		SSESafeCompress(5),
		SessionMiddleware(deps.Sessions),
		CSRFMiddleware(deps.Config.IsProduction(), deps.Config.TrustedOrigins()),
	)

	router.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if deps.Store == nil || deps.Store.Ping(r.Context()) != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "error"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	router.Group(func(protected chi.Router) {
		protected.Use(AuthRequired)
		protected.Get("/api/session", func(w http.ResponseWriter, r *http.Request) {
			session, ok := SessionFromContext(r.Context())
			if !ok {
				http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
				return
			}
			writeJSON(w, http.StatusOK, struct {
				Username string `json:"username"`
				Email    string `json:"email"`
			}{Username: session.Username, Email: session.Email})
		})
		protected.Get("/api/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
			session, ok := SessionFromContext(r.Context())
			if !ok {
				http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
				return
			}
			job, err := deps.Store.GetJob(r.Context(), chi.URLParam(r, "id"))
			if errors.Is(err, store.ErrNotFound) {
				http.NotFound(w, r)
				return
			}
			if err != nil {
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
			if !RequireOwner(w, session, job.OwnerUsername) {
				return
			}
			writeJSON(w, http.StatusOK, job)
		})
	})
	return router
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
