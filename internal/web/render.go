package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/dusaan-m/scoring-scraper/internal/config"
	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/email"
	"github.com/dusaan-m/scoring-scraper/internal/input"
	"github.com/dusaan-m/scoring-scraper/internal/scraper"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/web/views"
	"github.com/dusaan-m/scoring-scraper/internal/worker"
)

func renderTempl(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = c.Render(r.Context(), w)
}

func setToastTrigger(w http.ResponseWriter, message, kind string) {
	if strings.TrimSpace(message) == "" {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"showToast": map[string]string{
			"message": message,
			"type":    kind,
		},
	})
	if err != nil {
		return
	}
	w.Header().Set("HX-Trigger", string(payload))
}

func isHTMX(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true")
}

func redirectResponse(w http.ResponseWriter, r *http.Request, targetURL string) {
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", targetURL)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, targetURL, http.StatusSeeOther)
}

func layoutPropsFromRequest(r *http.Request, title, activeNav string) views.LayoutProps {
	props := views.LayoutProps{
		Title:     title,
		ActiveNav: activeNav,
		CSRFToken: CSRFTokenFromContext(r.Context()),
		Theme:     ThemeFromRequest(r),
	}
	if session, ok := SessionFromContext(r.Context()); ok {
		props.Authenticated = true
		props.Username = session.Username
	}
	return props
}

func (s *server) layoutProps(r *http.Request, title, activeNav string) views.LayoutProps {
	props := layoutPropsFromRequest(r, title, activeNav)
	if !props.Authenticated || s == nil || s.deps.Store == nil {
		return props
	}
	jobs, _, err := s.deps.Store.ListJobsByOwner(r.Context(), store.ListJobsFilter{
		OwnerUsername: props.Username,
		Limit:         25,
	})
	if err != nil {
		return props
	}
	for _, job := range jobs {
		switch job.Status {
		case domain.JobStatusQueued, domain.JobStatusRunning, domain.JobStatusPaused:
			if props.FirstActiveJobID == "" {
				props.FirstActiveJobID = job.ID
			}
			props.ActiveJobCount++
		}
	}
	return props
}

func isSMTPConfigured(cfg config.Config) bool {
	return strings.TrimSpace(cfg.SMTPHost) != "" &&
		(strings.TrimSpace(cfg.SMTPFrom) != "" || strings.TrimSpace(cfg.SMTPUser) != "")
}

func (s *server) smtpStatus() email.SMTPStatus {
	if s != nil && s.deps.SMTP != nil {
		return s.deps.SMTP.SMTPStatus()
	}
	if s != nil && isSMTPConfigured(s.deps.Config) {
		return email.SMTPStatus{
			Configured: true,
			Ready:      true,
		}
	}
	return email.SMTPStatus{
		Configured: false,
		Ready:      false,
		Reason:     "SMTP server is not configured",
	}
}

func clientFactoryForDeps(deps Dependencies) worker.ClientFactory {
	if deps.ClientFactory != nil {
		return deps.ClientFactory
	}
	return func(username, password string) (worker.ScraperClient, error) {
		return scraper.NewClient(username, password, scraper.ClientConfig{
			BaseURL:     deps.Config.ScoringBaseURL,
			InsecureTLS: deps.Config.ScoringInsecureTLS,
			Logger:      deps.Logger,
		})
	}
}

func estimateJobETA(
	ctx context.Context,
	dataStore *store.Store,
	cfg config.Config,
	validation *input.ValidationResult,
	currency string,
	categories []string,
	forceFresh bool,
) views.ETAEstimate {
	if validation == nil {
		return views.ETAEstimate{EstimatedDisplay: "-"}
	}
	groups := input.Deduplicate(validation.Companies)
	uniqueCount := len(groups)
	if uniqueCount == 0 {
		uniqueCount = validation.UniqueCompanies
	}

	needSkraceni := domain.RequiresSkraceni(categories)
	needKompletni := domain.RequiresKompletni(categories)
	needNetwork := domain.RequiresNetwork(categories)
	if !needSkraceni && !needKompletni && !needNetwork {
		needSkraceni = true
	}

	endpoints := make([]string, 0, 3)
	if needSkraceni {
		endpoints = append(endpoints, "Skraceni")
	}
	if needKompletni {
		endpoints = append(endpoints, "Kompletni 2021")
	}
	if needNetwork {
		endpoints = append(endpoints, "Ownership & Network")
	}

	cacheHits := 0
	if !forceFresh && dataStore != nil && uniqueCount > 0 {
		mbs := make([]string, 0, len(groups))
		for _, g := range groups {
			if g.Representative.MB != "" {
				mbs = append(mbs, g.Representative.MB)
			}
		}
		if len(mbs) > 0 {
			now := time.Now().UTC()
			if !needSkraceni && !needKompletni && needNetwork {
				ownHours := cfg.CacheOwnershipTTLHours
				if ownHours <= 0 {
					ownHours = 168
				}
				ttl := time.Duration(ownHours) * time.Hour
				if hits, err := dataStore.CountFreshOwnershipCacheHits(ctx, mbs, currency, ttl, now); err == nil {
					cacheHits = hits
				}
			} else {
				ttlHours := cfg.CacheFinancialsTTLHours
				if ttlHours <= 0 {
					ttlHours = 168
				}
				ttl := time.Duration(ttlHours) * time.Hour
				if hits, err := dataStore.CountFreshFinancialsCacheHits(ctx, mbs, currency, ttl, now); err == nil {
					cacheHits = hits
				}
			}
		}
	}
	if cacheHits > uniqueCount {
		cacheHits = uniqueCount
	}
	liveFetches := uniqueCount - cacheHits

	workers := cfg.ScraperWorkersPerJob
	if workers <= 0 {
		workers = 3
	}
	if liveFetches > 0 && workers > liveFetches {
		workers = liveFetches
	}

	// ~0.9s per company for search + parallel endpoints, scaled across concurrent workers,
	// respecting the default 4 req/s token bucket rate limiter.
	perCompanySec := 0.85
	if needKompletni {
		perCompanySec += 0.25
	}
	if needNetwork {
		perCompanySec += 0.25
	}

	estSec := 0
	display := "Instant (all cached)"
	if liveFetches > 0 {
		effWorkers := float64(workers)
		if effWorkers < 1 {
			effWorkers = 1
		}
		raw := math.Ceil(float64(liveFetches) * perCompanySec / effWorkers)
		if raw < 1 {
			raw = 1
		}
		estSec = int(raw)
		display = views.FormatDurationSec(estSec)
	} else if uniqueCount == 0 {
		display = "-"
	}

	return views.ETAEstimate{
		UniqueCompanies:  uniqueCount,
		CacheHits:        cacheHits,
		LiveFetches:      liveFetches,
		Workers:          max(workers, 1),
		Endpoints:        endpoints,
		EstimatedSeconds: estSec,
		EstimatedDisplay: display,
	}
}

func sanitizeDownloadFilename(name string) string {
	cleaned := strings.TrimSpace(name)
	if cleaned == "" {
		return "scoring_export"
	}
	var b strings.Builder
	for _, r := range cleaned {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "._")
	if out == "" {
		return "scoring_export"
	}
	return out
}
