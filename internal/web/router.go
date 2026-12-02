package web

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/dusaan-m/scoring-scraper/internal/config"
	"github.com/dusaan-m/scoring-scraper/internal/crypto"
	"github.com/dusaan-m/scoring-scraper/internal/email"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/web/assets"
	"github.com/dusaan-m/scoring-scraper/internal/web/views"
	"github.com/dusaan-m/scoring-scraper/internal/worker"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// SMTPChecker reports whether SMTP delivery is configured and verified ready.
type SMTPChecker interface {
	SMTPStatus() email.SMTPStatus
}

type Dependencies struct {
	Config        config.Config
	Logger        *slog.Logger
	Store         *store.Store
	Sessions      *crypto.SessionManager
	Hub           *worker.Hub
	Manager       *worker.Manager
	SMTP          SMTPChecker
	ClientFactory worker.ClientFactory
}

type server struct {
	deps          Dependencies
	logger        *slog.Logger
	uploads       *stagedUploadStore
	clientFactory worker.ClientFactory
}

func NewRouter(deps Dependencies) http.Handler {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	srv := &server{
		deps:          deps,
		logger:        logger,
		uploads:       newStagedUploadStore(),
		clientFactory: clientFactoryForDeps(deps),
	}

	router := chi.NewRouter()
	router.Use(
		middleware.RequestID,
		RealIP(deps.Config.TrustProxy),
		RequestLogger(logger),
		middleware.Recoverer,
		SecurityHeaders,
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

	staticHandler := http.StripPrefix("/static/", http.FileServer(http.FS(assets.StaticFS)))
	router.Handle("/static/*", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		staticHandler.ServeHTTP(w, r)
	}))
	router.Get("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/static/icons/favicon.svg", http.StatusMovedPermanently)
	})

	router.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		renderTempl(w, r, http.StatusNotFound, views.NotFoundPage(srv.layoutProps(r, "Page Not Found", "")))
	})

	router.Get("/login", srv.handleLoginGet)
	router.Post("/login", srv.handleLoginPost)
	router.Post("/logout", srv.handleLogoutPost)

	router.Group(func(protected chi.Router) {
		protected.Use(AuthRequired)

		// HTML Workspace, Job Dashboards, Explorer, History, Presets, Downloads
		protected.Get("/", srv.handleWorkspaceGet)
		protected.Post("/workspace/upload", srv.handleWorkspaceUpload)
		protected.Post("/workspace/paste", srv.handleWorkspacePaste)
		protected.Post("/workspace/remap", srv.handleWorkspaceRemap)
		protected.Post("/workspace/eta", srv.handleWorkspaceETA)
		protected.Post("/jobs", srv.handleCreateJob)

		protected.Get("/presets", srv.handleListPresets)
		protected.Post("/presets", srv.handleCreatePreset)
		protected.Delete("/presets/{id}", srv.handleDeletePreset)

		protected.Get("/history", srv.handleHistoryGet)
		protected.Get("/jobs/{id}", srv.handleJobDashboardGet)
		protected.Get("/jobs/{id}/events", srv.handleJobEventsSSE)
		protected.Get("/jobs/{id}/controls", srv.handleJobControlsGet)
		protected.Post("/jobs/{id}/pause", srv.handleJobPausePost)
		protected.Post("/jobs/{id}/resume", srv.handleJobResumePost)
		protected.Post("/jobs/{id}/cancel", srv.handleJobCancelPost)
		protected.Post("/jobs/{id}/retry-failed", srv.handleJobRetryFailedPost)
		protected.Delete("/jobs/{id}", srv.handleJobDelete)
		protected.Get("/jobs/{id}/explorer", srv.handleJobExplorerGet)

		protected.Get("/download/{id}", srv.handleDownloadGet)
		protected.Get("/example-csv", srv.handleExampleCSVGet)
		protected.Get("/api/example-csv", srv.handleExampleCSVGet)

		// JSON API endpoints
		protected.Get("/api/session", func(w http.ResponseWriter, r *http.Request) {
			session, ok := SessionFromContext(r.Context())
			if !ok {
				http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
				return
			}
			writeJSON(w, http.StatusOK, struct {
				Username string `json:"username"`
			}{Username: session.Username})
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
