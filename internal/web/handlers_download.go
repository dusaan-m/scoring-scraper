package web

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/export"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/web/assets"
	"github.com/go-chi/chi/v5"
)

const xlsxContentType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

func (s *server) handleDownloadGet(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	jobID := chi.URLParam(r, "id")
	job, err := s.deps.Store.GetJob(r.Context(), jobID)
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
	if job.ProcessedCount == 0 && strings.TrimSpace(job.ResultXlsxPath) == "" {
		http.Error(w, "No processed results are available to download yet.", http.StatusConflict)
		return
	}

	filename := downloadWorkbookName(job)

	if path := strings.TrimSpace(job.ResultXlsxPath); path != "" && job.Status.IsTerminal() {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			w.Header().Set("Content-Type", xlsxContentType)
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		}
	}

	items, err := s.deps.Store.GetJobItems(r.Context(), job.ID)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	var buf bytes.Buffer
	if err := export.WriteWorkbook(&buf, *job, items, time.Now().UTC()); err != nil {
		s.logger.ErrorContext(r.Context(), "generate workbook on demand failed", "job_id", job.ID, "error", err)
		http.Error(w, "Failed to generate Excel workbook.", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", xlsxContentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (s *server) handleExampleCSVGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="Pretraga_8.7.2025._12_09.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(assets.ExampleCSV)
}

func downloadWorkbookName(job *domain.Job) string {
	base := strings.TrimSuffix(strings.TrimSpace(job.SourceFilename), filepath.Ext(strings.TrimSpace(job.SourceFilename)))
	if base == "" {
		base = "scoring_export_" + job.ID[:min(8, len(job.ID))]
	}
	base = sanitizeDownloadFilename(base)
	suffix := ""
	if job.Status != domain.JobStatusCompleted {
		suffix = "_partial"
	}
	return base + suffix + ".xlsx"
}
