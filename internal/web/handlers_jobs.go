package web

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/web/views"
	"github.com/dusaan-m/scoring-scraper/internal/worker"
	"github.com/go-chi/chi/v5"
)

const historyPageSize = 20

func (s *server) handleHistoryGet(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}

	props, err := s.buildJobHistoryProps(r, session.Username)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	if isHTMX(r) && r.Header.Get("HX-Target") == "history-table-container" {
		renderTempl(w, r, http.StatusOK, views.JobHistoryTable(props))
		return
	}
	renderTempl(w, r, http.StatusOK, views.JobHistoryPage(props))
}

func (s *server) buildJobHistoryProps(r *http.Request, username string) (views.JobHistoryProps, error) {
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	page := 1
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 0 {
		page = p
	}

	var jobs []domain.Job
	var total int
	var err error
	if query == "" {
		jobs, total, err = s.deps.Store.ListJobsByOwner(r.Context(), store.ListJobsFilter{
			OwnerUsername: username,
			Status:        domain.JobStatus(statusFilter),
			Limit:         historyPageSize,
			Offset:        (page - 1) * historyPageSize,
		})
		if err != nil {
			return views.JobHistoryProps{}, err
		}
	} else {
		all, _, err := s.deps.Store.ListJobsByOwner(r.Context(), store.ListJobsFilter{
			OwnerUsername: username,
			Status:        domain.JobStatus(statusFilter),
		})
		if err != nil {
			return views.JobHistoryProps{}, err
		}
		lowerQ := strings.ToLower(query)
		filtered := make([]domain.Job, 0, len(all))
		for _, job := range all {
			if strings.Contains(strings.ToLower(job.SourceFilename), lowerQ) ||
				strings.Contains(strings.ToLower(job.ID), lowerQ) {
				filtered = append(filtered, job)
			}
		}
		total = len(filtered)
		start := (page - 1) * historyPageSize
		if start < total {
			end := min(start+historyPageSize, total)
			jobs = filtered[start:end]
		}
	}

	totalPages := (total + historyPageSize - 1) / historyPageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}

	return views.JobHistoryProps{
		Layout:       s.layoutProps(r, "Job History", "history"),
		Jobs:         jobs,
		StatusFilter: statusFilter,
		Query:        query,
		Page:         page,
		TotalPages:   totalPages,
		TotalJobs:    total,
	}, nil
}

func (s *server) handleJobDashboardGet(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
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

	items, err := s.deps.Store.GetJobItems(r.Context(), job.ID)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	initData := views.JobDashboardInitData{
		JobID:           job.ID,
		Status:          string(job.Status),
		Processed:       job.ProcessedCount,
		Total:           job.TotalRows,
		UniqueCompanies: job.UniqueCompanies,
		Success:         job.SuccessCount,
		Failed:          job.FailedCount,
		NoData:          job.NoDataCount,
		CacheHits:       job.CacheHitCount,
		Percent:         views.JobPercent(*job),
		ETASeconds:      -1,
		ErrorMessage:    job.ErrorMessage,
		InitialFeed:     buildInitialFeed(items, s.deps.Hub, job.ID),
	}
	if job.Status == domain.JobStatusCompleted {
		initData.ETASeconds = 0
	}
	if s.deps.Hub != nil {
		if snap, hasSnap := s.deps.Hub.Snapshot(job.ID); hasSnap {
			initData.Status = string(snap.Status)
			initData.Processed = snap.Processed
			if snap.Total > 0 {
				initData.Total = snap.Total
			}
			if snap.UniqueCompanies > 0 {
				initData.UniqueCompanies = snap.UniqueCompanies
			}
			initData.Success = snap.Success
			initData.Failed = snap.Failed
			initData.NoData = snap.NoData
			initData.CacheHits = snap.CacheHits
			initData.Percent = snap.Percent
			initData.CompaniesPerMin = snap.CompaniesPerMin
			initData.SecondsPerCompany = snap.SecondsPerCompany
			initData.ETASeconds = snap.ETASeconds
			initData.ActiveCompanies = append([]string(nil), snap.ActiveCompanies...)
		}
	}

	title := "Job Dashboard"
	if job.SourceFilename != "" {
		title = job.SourceFilename
	}
	renderTempl(w, r, http.StatusOK, views.JobDashboardPage(views.JobDashboardProps{
		Layout:   s.layoutProps(r, title, "history"),
		Job:      *job,
		InitData: initData,
	}))
}

func (s *server) handleJobEventsSSE(w http.ResponseWriter, r *http.Request) {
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
	if s.deps.Hub == nil {
		http.Error(w, "SSE hub is not configured", http.StatusServiceUnavailable)
		return
	}

	if _, hasSnap := s.deps.Hub.Snapshot(job.ID); !hasSnap {
		s.deps.Hub.InitJob(
			job.ID,
			job.Status,
			job.TotalRows,
			job.UniqueCompanies,
			job.ProcessedCount,
			job.SuccessCount,
			job.FailedCount,
			job.NoDataCount,
			job.CacheHitCount,
		)
	}
	s.deps.Hub.ServeSSE(w, r, job.ID)
}

func (s *server) handleJobControlsGet(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	job, err := s.deps.Store.GetJob(r.Context(), chi.URLParam(r, "id"))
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
	renderTempl(w, r, http.StatusOK, views.JobControlsPartial(*job))
}

func (s *server) handleJobPausePost(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if s.deps.Manager == nil {
		http.Error(w, "Worker manager is not configured", http.StatusServiceUnavailable)
		return
	}
	jobID := chi.URLParam(r, "id")
	if err := s.deps.Manager.PauseJob(r.Context(), jobID, session.Username); err != nil {
		writeManagerActionError(w, r, err)
		return
	}
	job, err := s.deps.Store.GetJob(r.Context(), jobID)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	setToastTrigger(w, "Job paused", "info")
	renderTempl(w, r, http.StatusOK, views.JobControlsPartial(*job))
}

func (s *server) handleJobResumePost(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if s.deps.Manager == nil {
		http.Error(w, "Worker manager is not configured", http.StatusServiceUnavailable)
		return
	}
	jobID := chi.URLParam(r, "id")
	existing, err := s.deps.Store.GetJob(r.Context(), jobID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if !RequireOwner(w, session, existing.OwnerUsername) {
		return
	}

	wasInterrupted := existing.Status == domain.JobStatusInterrupted
	if err := s.deps.Manager.ResumeJob(r.Context(), jobID, session.Username, worker.Credentials{
		Username: session.Username,
		Password: session.Password,
	}); err != nil {
		writeManagerActionError(w, r, err)
		return
	}

	if wasInterrupted || r.Header.Get("HX-Target") != "job-controls" {
		setToastTrigger(w, "Job resumed from checkpoint", "success")
		redirectResponse(w, r, "/jobs/"+jobID)
		return
	}
	updated, err := s.deps.Store.GetJob(r.Context(), jobID)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	setToastTrigger(w, "Job resumed", "success")
	renderTempl(w, r, http.StatusOK, views.JobControlsPartial(*updated))
}

func (s *server) handleJobCancelPost(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if s.deps.Manager == nil {
		http.Error(w, "Worker manager is not configured", http.StatusServiceUnavailable)
		return
	}
	jobID := chi.URLParam(r, "id")
	if err := s.deps.Manager.CancelJob(r.Context(), jobID, session.Username); err != nil {
		writeManagerActionError(w, r, err)
		return
	}
	job, err := s.deps.Store.GetJob(r.Context(), jobID)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	setToastTrigger(w, "Job cancelled", "info")
	renderTempl(w, r, http.StatusOK, views.JobControlsPartial(*job))
}

func (s *server) handleJobRetryFailedPost(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if s.deps.Manager == nil {
		http.Error(w, "Worker manager is not configured", http.StatusServiceUnavailable)
		return
	}
	jobID := chi.URLParam(r, "id")
	if err := s.deps.Manager.RetryFailed(r.Context(), jobID, session.Username, worker.Credentials{
		Username: session.Username,
		Password: session.Password,
	}); err != nil {
		writeManagerActionError(w, r, err)
		return
	}
	setToastTrigger(w, "Retrying failed companies", "success")
	redirectResponse(w, r, "/jobs/"+jobID)
}

func (s *server) handleJobDelete(w http.ResponseWriter, r *http.Request) {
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
	if !job.Status.IsTerminal() && job.Status != domain.JobStatusInterrupted {
		http.Error(w, "Cancel or finish this job before deleting it.", http.StatusConflict)
		return
	}

	if path := strings.TrimSpace(job.ResultXlsxPath); path != "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.logger.WarnContext(r.Context(), "remove exported workbook on job delete", "job_id", job.ID, "error", err)
		}
	}
	if err := s.deps.Store.DeleteJob(r.Context(), job.ID, session.Username); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	if isHTMX(r) {
		props, err := s.buildJobHistoryProps(r, session.Username)
		if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		setToastTrigger(w, "Job deleted", "info")
		renderTempl(w, r, http.StatusOK, views.JobHistoryTable(props))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeManagerActionError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, worker.ErrForbidden):
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
	case errors.Is(err, worker.ErrInvalidState), errors.Is(err, worker.ErrNoFailedItems):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, worker.ErrMissingCredentials):
		http.Error(w, err.Error(), http.StatusUnauthorized)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func buildInitialFeed(items []domain.JobItem, hub *worker.Hub, jobID string) []views.DashboardFeedItem {
	feed := make([]views.DashboardFeedItem, 0, 64)
	for i := len(items) - 1; i >= 0 && len(feed) < 50; i-- {
		it := items[i]
		if it.Status == domain.JobItemStatusPending {
			continue
		}
		ts := ""
		if it.ProcessedAt != nil {
			ts = it.ProcessedAt.UTC().Format(time.RFC3339)
		}
		feed = append(feed, views.DashboardFeedItem{
			Kind:       "item",
			RowIndex:   it.RowIndex,
			MB:         it.MB,
			Naziv:      firstNonEmpty(it.ResolvedName, it.Naziv, it.MB),
			Status:     string(it.Status),
			FromCache:  it.FromCache,
			DurationMS: it.DurationMS,
			Message:    domain.FormatItemIssues(it.ErrorMessage, it.Warnings),
			Timestamp:  ts,
		})
	}
	if hub != nil {
		logs := hub.RecentLogs(jobID)
		for i := len(logs) - 1; i >= 0; i-- {
			ev := logs[i]
			feed = append(feed, views.DashboardFeedItem{
				Kind:      "log",
				Level:     ev.Level,
				Message:   ev.Message,
				Timestamp: ev.Timestamp.UTC().Format(time.RFC3339),
			})
		}
	}
	return feed
}
