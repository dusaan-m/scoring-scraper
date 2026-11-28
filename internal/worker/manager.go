package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/email"
	"github.com/dusaan-m/scoring-scraper/internal/export"
	"github.com/dusaan-m/scoring-scraper/internal/input"
	"github.com/dusaan-m/scoring-scraper/internal/scraper"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/google/uuid"
)

var (
	ErrForbidden           = errors.New("forbidden")
	ErrInvalidState        = errors.New("invalid job state")
	ErrMissingCredentials  = errors.New("missing credentials")
	ErrNoFailedItems       = errors.New("no failed items to retry")
	ErrManagerShuttingDown = errors.New("worker manager is shutting down")
)

const (
	defaultWorkersPerJob      = 3
	defaultMaxGlobalWorkers   = 12
	defaultCacheTTL           = 168 * time.Hour
	defaultPersistTimeout     = 10 * time.Second
	defaultEmailNotifyTimeout = 30 * time.Second
)

// Credentials holds scoring.rs login credentials in memory only.
type Credentials struct {
	Username string
	Password string
}

// LogValue redacts the password when Credentials is passed to slog.
func (c Credentials) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("username", c.Username),
		slog.String("password", "[REDACTED]"),
	)
}

func (c Credentials) valid() bool {
	return strings.TrimSpace(c.Username) != "" && strings.TrimSpace(c.Password) != ""
}

// ScraperClient abstracts scraping operations against scoring.rs.
type ScraperClient interface {
	Login(ctx context.Context) error
	ScrapeCompany(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error)
}

// Notifier dispatches terminal job notification emails.
type Notifier interface {
	SendJobNotification(ctx context.Context, job domain.Job, status email.NotificationStatus) error
}

// ClientFactory creates an isolated ScraperClient for a single job run.
type ClientFactory func(username, password string) (ScraperClient, error)

// ManagerConfig configures the job queue and concurrent scraper worker pool.
type ManagerConfig struct {
	Store              *store.Store
	Hub                *Hub
	Notifier           Notifier
	ClientFactory      ClientFactory
	ScoringBaseURL     string
	ScoringInsecureTLS bool
	DataDir            string
	WorkersPerJob      int
	MaxGlobalWorkers   int
	FinancialsCacheTTL time.Duration
	OwnershipCacheTTL  time.Duration
	Logger             *slog.Logger
	Now                func() time.Time
}

// SubmitJobRequest specifies the inputs and configuration for a new scrape job.
type SubmitJobRequest struct {
	ID              string
	OwnerUsername   string
	Credentials     Credentials
	DeliveryEmails  []string
	SourceFilename  string
	SourceType      string
	OriginalHeaders []string
	Companies       []domain.CompanyInput
	Config          domain.JobConfig
}

type stopReason uint8

const (
	stopReasonNone stopReason = iota
	stopReasonCancel
	stopReasonShutdown
	stopReasonFatal
)

type pauseGate struct {
	mu       sync.Mutex
	paused   bool
	resumeCh chan struct{}
}

func newPauseGate() *pauseGate {
	return &pauseGate{}
}

func (g *pauseGate) Pause() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.paused {
		return false
	}
	g.paused = true
	g.resumeCh = make(chan struct{})
	return true
}

func (g *pauseGate) Resume() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.paused {
		return false
	}
	g.paused = false
	close(g.resumeCh)
	g.resumeCh = nil
	return true
}

func (g *pauseGate) IsPaused() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.paused
}

func (g *pauseGate) Wait(ctx context.Context) error {
	for {
		g.mu.Lock()
		if !g.paused {
			g.mu.Unlock()
			return ctx.Err()
		}
		ch := g.resumeCh
		g.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}

type activeJob struct {
	id        string
	owner     string
	cancel    context.CancelFunc
	pauseGate *pauseGate
	stateMu   sync.Mutex

	mu         sync.Mutex
	stopReason stopReason
	fatalErr   error
}

func (a *activeJob) requestStop(reason stopReason, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopReason == stopReasonNone || reason == stopReasonShutdown {
		a.stopReason = reason
		if err != nil {
			a.fatalErr = err
		}
	}
}

func (a *activeJob) currentStopReason() (stopReason, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopReason, a.fatalErr
}

// Manager coordinates per-user FIFO queues, bounded scraping concurrency,
// pause/resume/cancel lifecycle, checkpoint recovery, and in-memory credentials.
type Manager struct {
	store              *store.Store
	hub                *Hub
	notifier           Notifier
	clientFactory      ClientFactory
	dataDir            string
	workersPerJob      int
	maxGlobalWorkers   int
	financialsCacheTTL time.Duration
	ownershipCacheTTL  time.Duration
	logger             *slog.Logger
	now                func() time.Time

	globalSem chan struct{}
	wg        sync.WaitGroup

	mu            sync.Mutex
	shuttingDown  bool
	activeByOwner map[string]*activeJob
	activeByID    map[string]*activeJob
	queues        map[string][]string
	creds         map[string]Credentials
	doneWaiters   map[string]chan struct{}
}

// NewManager creates a worker Manager with bounded global concurrency.
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.Store == nil {
		return nil, errors.New("worker manager requires a store")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Hub == nil {
		cfg.Hub = NewHub(HubConfig{Now: cfg.Now, Logger: cfg.Logger})
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		cfg.DataDir = "data"
	}
	if cfg.WorkersPerJob <= 0 {
		cfg.WorkersPerJob = defaultWorkersPerJob
	}
	if cfg.MaxGlobalWorkers <= 0 {
		cfg.MaxGlobalWorkers = defaultMaxGlobalWorkers
	}
	if cfg.WorkersPerJob > cfg.MaxGlobalWorkers {
		cfg.WorkersPerJob = cfg.MaxGlobalWorkers
	}
	if cfg.FinancialsCacheTTL <= 0 {
		cfg.FinancialsCacheTTL = defaultCacheTTL
	}
	if cfg.OwnershipCacheTTL <= 0 {
		cfg.OwnershipCacheTTL = defaultCacheTTL
	}

	factory := cfg.ClientFactory
	if factory == nil {
		baseURL := cfg.ScoringBaseURL
		insecureTLS := cfg.ScoringInsecureTLS
		logger := cfg.Logger
		factory = func(username, password string) (ScraperClient, error) {
			return scraper.NewClient(username, password, scraper.ClientConfig{
				BaseURL:     baseURL,
				InsecureTLS: insecureTLS,
				Logger:      logger,
			})
		}
	}

	return &Manager{
		store:              cfg.Store,
		hub:                cfg.Hub,
		notifier:           cfg.Notifier,
		clientFactory:      factory,
		dataDir:            cfg.DataDir,
		workersPerJob:      cfg.WorkersPerJob,
		maxGlobalWorkers:   cfg.MaxGlobalWorkers,
		financialsCacheTTL: cfg.FinancialsCacheTTL,
		ownershipCacheTTL:  cfg.OwnershipCacheTTL,
		logger:             cfg.Logger,
		now:                cfg.Now,
		globalSem:          make(chan struct{}, cfg.MaxGlobalWorkers),
		activeByOwner:      make(map[string]*activeJob),
		activeByID:         make(map[string]*activeJob),
		queues:             make(map[string][]string),
		creds:              make(map[string]Credentials),
		doneWaiters:        make(map[string]chan struct{}),
	}, nil
}

// Hub returns the SSE Hub used by this manager.
func (m *Manager) Hub() *Hub {
	return m.hub
}

// RecoverInterrupted marks any non-terminal jobs left from a previous run as interrupted.
func (m *Manager) RecoverInterrupted(ctx context.Context) (int64, error) {
	return m.store.MarkInterruptedJobs(ctx)
}

// SubmitJob persists a new job and its items, holds credentials in memory, and
// starts or enqueues the job according to the owner's FIFO queue.
func (m *Manager) SubmitJob(ctx context.Context, req SubmitJobRequest) (*domain.Job, error) {
	if !req.Credentials.valid() {
		return nil, ErrMissingCredentials
	}
	if len(req.Companies) == 0 {
		return nil, errors.New("at least one company is required")
	}

	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		return nil, ErrManagerShuttingDown
	}
	m.mu.Unlock()

	owner := normalizeOwner(req.OwnerUsername)
	if owner == "" {
		owner = normalizeOwner(req.Credentials.Username)
	}
	jobID := strings.TrimSpace(req.ID)
	if jobID == "" {
		jobID = uuid.NewString()
	}

	currency := strings.TrimSpace(req.Config.Currency)
	if currency == "" {
		currency = domain.CurrencyEUR
	}

	dedupGroups := input.Deduplicate(req.Companies)
	uniqueCompanies := len(dedupGroups)
	if uniqueCompanies == 0 {
		uniqueCompanies = len(req.Companies)
	}

	now := m.now().UTC()
	job := &domain.Job{
		ID:                 jobID,
		OwnerUsername:      owner,
		DeliveryEmails:     append([]string(nil), req.DeliveryEmails...),
		Status:             domain.JobStatusQueued,
		SourceFilename:     req.SourceFilename,
		SourceType:         req.SourceType,
		Currency:           currency,
		SelectedYears:      append([]int(nil), req.Config.SelectedYears...),
		SelectedCategories: append([]string(nil), req.Config.SelectedCategories...),
		EnrichOriginal:     req.Config.EnrichOriginal,
		IncludeDerived:     req.Config.IncludeDerived,
		ForceFresh:         req.Config.ForceFresh,
		EmailSettings: domain.EmailSettings{
			Enabled:    req.Config.EmailSettings.Enabled,
			OnSuccess:  req.Config.EmailSettings.OnSuccess,
			OnFailure:  req.Config.EmailSettings.OnFailure,
			OnCancel:   req.Config.EmailSettings.OnCancel,
			Recipients: append([]string(nil), req.Config.EmailSettings.Recipients...),
		},
		OriginalHeaders: append([]string(nil), req.OriginalHeaders...),
		TotalRows:       len(req.Companies),
		UniqueCompanies: uniqueCompanies,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	if err := m.store.CreateJob(ctx, job); err != nil {
		return nil, fmt.Errorf("create job: %w", err)
	}

	items := make([]domain.JobItem, len(req.Companies))
	for i, c := range req.Companies {
		primaryID := c.PrimaryIdentifier
		idType := c.IdentifierType
		if primaryID == "" {
			if c.MB != "" {
				primaryID, idType = c.MB, "mb"
			} else {
				primaryID, idType = c.Naziv, "naziv"
			}
		}
		items[i] = domain.JobItem{
			JobID:             jobID,
			RowIndex:          c.RowIndex,
			MB:                c.MB,
			Naziv:             c.Naziv,
			PrimaryIdentifier: primaryID,
			IdentifierType:    idType,
			OriginalRow:       c.OriginalRow,
			Status:            domain.JobItemStatusPending,
		}
	}
	if err := m.store.CreateJobItems(ctx, items); err != nil {
		_ = m.store.DeleteJob(context.Background(), jobID, owner)
		return nil, fmt.Errorf("create job items: %w", err)
	}

	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		_ = m.store.UpdateJobStatus(context.Background(), jobID, domain.JobStatusInterrupted, "interrupted by server shutdown")
		return nil, ErrManagerShuttingDown
	}
	m.creds[jobID] = req.Credentials
	m.ensureWaiterLocked(jobID)
	m.hub.InitJob(jobID, domain.JobStatusQueued, job.TotalRows, job.UniqueCompanies, 0, 0, 0, 0, 0)
	m.queues[owner] = append(m.queues[owner], jobID)
	m.dispatchLocked(owner)
	m.mu.Unlock()

	return job, nil
}

// PauseJob pauses an active running job after its currently in-flight item requests finish.
func (m *Manager) PauseJob(ctx context.Context, jobID, ownerUsername string) error {
	job, err := m.store.GetJob(ctx, jobID)
	if err != nil {
		return err
	}
	if !sameOwner(job.OwnerUsername, ownerUsername) {
		return ErrForbidden
	}

	m.mu.Lock()
	active, ok := m.activeByID[jobID]
	m.mu.Unlock()
	if !ok {
		return ErrInvalidState
	}

	active.stateMu.Lock()
	defer active.stateMu.Unlock()

	if reason, _ := active.currentStopReason(); reason != stopReasonNone {
		return ErrInvalidState
	}
	if !active.pauseGate.Pause() {
		return ErrInvalidState
	}

	if err := m.store.UpdateJobStatus(ctx, jobID, domain.JobStatusPaused, ""); err != nil {
		active.pauseGate.Resume()
		return fmt.Errorf("persist paused state: %w", err)
	}
	m.hub.MarkPaused(jobID, "Job paused")
	return nil
}

// ResumeJob resumes either an active paused job or a checkpoint-interrupted job.
func (m *Manager) ResumeJob(ctx context.Context, jobID, ownerUsername string, creds Credentials) error {
	job, err := m.store.GetJob(ctx, jobID)
	if err != nil {
		return err
	}
	owner := normalizeOwner(job.OwnerUsername)
	if !sameOwner(owner, ownerUsername) {
		return ErrForbidden
	}

	m.mu.Lock()
	active, ok := m.activeByID[jobID]
	if ok {
		m.mu.Unlock()
		active.stateMu.Lock()
		defer active.stateMu.Unlock()

		if reason, _ := active.currentStopReason(); reason != stopReasonNone {
			return ErrInvalidState
		}
		if !active.pauseGate.Resume() {
			return ErrInvalidState
		}

		if err := m.store.UpdateJobStatus(ctx, jobID, domain.JobStatusRunning, ""); err != nil {
			active.pauseGate.Pause()
			return fmt.Errorf("persist running state: %w", err)
		}
		m.hub.MarkRunning(jobID)
		m.hub.PublishStatus(jobID, domain.JobStatusRunning, "Job resumed")
		return nil
	}
	if m.shuttingDown {
		m.mu.Unlock()
		return ErrManagerShuttingDown
	}
	m.mu.Unlock()

	if job.Status != domain.JobStatusInterrupted {
		return ErrInvalidState
	}
	if !creds.valid() {
		return ErrMissingCredentials
	}

	if err := m.store.UpdateJobStatus(ctx, jobID, domain.JobStatusQueued, ""); err != nil {
		return fmt.Errorf("re-queue interrupted job: %w", err)
	}

	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		_ = m.store.UpdateJobStatus(context.Background(), jobID, domain.JobStatusInterrupted, "interrupted by server shutdown")
		return ErrManagerShuttingDown
	}
	m.creds[jobID] = creds
	m.ensureWaiterLocked(jobID)
	m.hub.InitJob(
		jobID,
		domain.JobStatusQueued,
		job.TotalRows,
		job.UniqueCompanies,
		job.ProcessedCount,
		job.SuccessCount,
		job.FailedCount,
		job.NoDataCount,
		job.CacheHitCount,
	)
	m.queues[owner] = append(m.queues[owner], jobID)
	m.dispatchLocked(owner)
	m.mu.Unlock()

	return nil
}

// CancelJob cancels a running, paused, queued, or interrupted job, wipes its
// credentials, exports partial results if any progress exists, and notifies if configured.
func (m *Manager) CancelJob(ctx context.Context, jobID, ownerUsername string) error {
	job, err := m.store.GetJob(ctx, jobID)
	if err != nil {
		return err
	}
	owner := normalizeOwner(job.OwnerUsername)
	if !sameOwner(owner, ownerUsername) {
		return ErrForbidden
	}

	m.mu.Lock()
	if active, ok := m.activeByID[jobID]; ok {
		active.requestStop(stopReasonCancel, nil)
		active.cancel()
		m.mu.Unlock()
		return nil
	}

	if removeFromQueue(m.queues, owner, jobID) {
		delete(m.creds, jobID)
		m.mu.Unlock()

		if err := m.store.UpdateJobStatus(ctx, jobID, domain.JobStatusCancelled, "Job cancelled"); err != nil {
			return fmt.Errorf("cancel queued job: %w", err)
		}
		m.notifyStatus(ctx, jobID, email.StatusCancelled)
		m.hub.MarkTerminal(jobID, domain.JobStatusCancelled, "Job cancelled")
		m.closeWaiter(jobID)
		return nil
	}
	m.mu.Unlock()

	if job.Status != domain.JobStatusInterrupted {
		return ErrInvalidState
	}

	m.mu.Lock()
	delete(m.creds, jobID)
	m.mu.Unlock()

	if job.ProcessedCount > 0 && strings.TrimSpace(job.ResultXlsxPath) == "" {
		items, err := m.store.GetJobItems(ctx, jobID)
		if err != nil {
			return fmt.Errorf("load items for partial export: %w", err)
		}
		partialPath := m.partialExportPath(jobID)
		if err := export.ExportToFile(partialPath, *job, items, m.now().UTC()); err != nil {
			return fmt.Errorf("export partial workbook: %w", err)
		}
		if err := m.store.UpdateJobResultPath(ctx, jobID, partialPath); err != nil {
			return fmt.Errorf("save partial workbook path: %w", err)
		}
	}

	if err := m.store.UpdateJobStatus(ctx, jobID, domain.JobStatusCancelled, "Job cancelled"); err != nil {
		return fmt.Errorf("cancel interrupted job: %w", err)
	}
	m.notifyStatus(ctx, jobID, email.StatusCancelled)
	m.hub.MarkTerminal(jobID, domain.JobStatusCancelled, "Job cancelled")
	m.closeWaiter(jobID)
	return nil
}

// RetryFailed resets failed items for a terminal job back to pending, forces a
// fresh scrape for those items, and enqueues the job for execution.
func (m *Manager) RetryFailed(ctx context.Context, jobID, ownerUsername string, creds Credentials) error {
	if !creds.valid() {
		return ErrMissingCredentials
	}

	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		return ErrManagerShuttingDown
	}
	m.mu.Unlock()

	job, err := m.store.GetJob(ctx, jobID)
	if err != nil {
		return err
	}
	owner := normalizeOwner(job.OwnerUsername)
	if !sameOwner(owner, ownerUsername) {
		return ErrForbidden
	}
	if !job.Status.IsTerminal() {
		return ErrInvalidState
	}

	resetCount, err := m.store.ResetFailedJobItems(ctx, jobID)
	if err != nil {
		return fmt.Errorf("reset failed job items: %w", err)
	}
	if resetCount == 0 {
		return ErrNoFailedItems
	}

	allItems, err := m.store.GetJobItems(ctx, jobID)
	if err != nil {
		return fmt.Errorf("reload job items for retry: %w", err)
	}
	processed, success, failed, noData, cacheHits := tallyCompletedItems(allItems)
	if err := m.store.UpdateJobProgress(ctx, jobID, processed, success, failed, noData, cacheHits); err != nil {
		return fmt.Errorf("update job progress for retry: %w", err)
	}
	if err := m.store.UpdateJobForceFresh(ctx, jobID, true); err != nil {
		return fmt.Errorf("set force_fresh for retry: %w", err)
	}
	if err := m.store.UpdateJobStatus(ctx, jobID, domain.JobStatusQueued, ""); err != nil {
		return fmt.Errorf("re-queue job for retry: %w", err)
	}

	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		_ = m.store.UpdateJobStatus(context.Background(), jobID, domain.JobStatusInterrupted, "interrupted by server shutdown")
		return ErrManagerShuttingDown
	}
	m.creds[jobID] = creds
	m.ensureWaiterLocked(jobID)
	m.hub.InitJob(
		jobID,
		domain.JobStatusQueued,
		job.TotalRows,
		job.UniqueCompanies,
		processed,
		success,
		failed,
		noData,
		cacheHits,
	)
	m.queues[owner] = append(m.queues[owner], jobID)
	m.dispatchLocked(owner)
	m.mu.Unlock()

	return nil
}

// Shutdown interrupts all queued and running jobs, clears in-memory credentials,
// and waits for active workers to checkpoint and exit until ctx expires.
func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	m.shuttingDown = true

	var queuedIDs []string
	for owner, q := range m.queues {
		queuedIDs = append(queuedIDs, q...)
		delete(m.queues, owner)
	}
	clear(m.creds)

	for _, active := range m.activeByID {
		active.requestStop(stopReasonShutdown, nil)
		active.cancel()
	}
	m.mu.Unlock()

	persistCtx, cancelPersist := context.WithTimeout(context.Background(), defaultPersistTimeout)
	defer cancelPersist()
	for _, jobID := range queuedIDs {
		if err := m.store.UpdateJobStatus(persistCtx, jobID, domain.JobStatusInterrupted, "interrupted by server shutdown"); err != nil {
			m.logger.Warn("failed to mark queued job interrupted on shutdown", "job_id", jobID, "error", err)
		}
		m.hub.MarkTerminal(jobID, domain.JobStatusInterrupted, "interrupted by server shutdown")
		m.closeWaiter(jobID)
	}

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitJob blocks until jobID is no longer queued or active, or ctx is cancelled.
func (m *Manager) WaitJob(ctx context.Context, jobID string) error {
	m.mu.Lock()
	ch, ok := m.doneWaiters[jobID]
	m.mu.Unlock()
	if !ok {
		if _, err := m.store.GetJob(ctx, jobID); err != nil {
			return err
		}
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// HasCredentials reports whether in-memory credentials are currently retained for jobID.
func (m *Manager) HasCredentials(jobID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.creds[jobID]
	return ok
}

func (m *Manager) dispatchLocked(owner string) {
	if m.shuttingDown || m.activeByOwner[owner] != nil {
		return
	}
	queue := m.queues[owner]
	for len(queue) > 0 {
		nextID := queue[0]
		queue = queue[1:]
		if len(queue) == 0 {
			delete(m.queues, owner)
		} else {
			m.queues[owner] = queue
		}

		creds, hasCreds := m.creds[nextID]
		if !hasCreds {
			m.closeWaiterLocked(nextID)
			continue
		}

		runCtx, cancel := context.WithCancel(context.Background())
		active := &activeJob{
			id:        nextID,
			owner:     owner,
			cancel:    cancel,
			pauseGate: newPauseGate(),
		}
		m.activeByOwner[owner] = active
		m.activeByID[nextID] = active
		m.wg.Add(1)
		go func(a *activeJob, c Credentials) {
			defer m.wg.Done()
			m.runJob(runCtx, a, c)
		}(active, creds)
		return
	}
}

func (m *Manager) wipeCredentials(jobID string) {
	m.mu.Lock()
	delete(m.creds, jobID)
	m.mu.Unlock()
}

func (m *Manager) finishJob(active *activeJob, dispatchNext bool) {
	m.mu.Lock()
	if m.activeByOwner[active.owner] == active {
		delete(m.activeByOwner, active.owner)
	}
	if m.activeByID[active.id] == active {
		delete(m.activeByID, active.id)
	}
	delete(m.creds, active.id)
	m.closeWaiterLocked(active.id)
	if dispatchNext && !m.shuttingDown {
		m.dispatchLocked(active.owner)
	}
	m.mu.Unlock()
}

func (m *Manager) ensureWaiterLocked(jobID string) {
	if m.doneWaiters[jobID] == nil {
		m.doneWaiters[jobID] = make(chan struct{})
	}
}

func (m *Manager) closeWaiter(jobID string) {
	m.mu.Lock()
	m.closeWaiterLocked(jobID)
	m.mu.Unlock()
}

func (m *Manager) closeWaiterLocked(jobID string) {
	if ch, ok := m.doneWaiters[jobID]; ok {
		delete(m.doneWaiters, jobID)
		close(ch)
	}
}

func (m *Manager) fullExportPath(jobID string) string {
	return filepath.Join(m.dataDir, "exports", jobID+".xlsx")
}

func (m *Manager) partialExportPath(jobID string) string {
	return filepath.Join(m.dataDir, "exports", jobID+"_partial.xlsx")
}

func (m *Manager) notifyStatus(ctx context.Context, jobID string, status email.NotificationStatus) {
	if m.notifier == nil {
		return
	}
	job, err := m.store.GetJob(ctx, jobID)
	if err != nil {
		m.logger.Warn("failed to load job for email notification", "job_id", jobID, "error", err)
		return
	}
	notifyCtx, cancel := context.WithTimeout(context.Background(), defaultEmailNotifyTimeout)
	defer cancel()
	if err := m.notifier.SendJobNotification(notifyCtx, *job, status); err != nil {
		m.logger.Warn("failed to send job notification email", "job_id", jobID, "status", status, "error", err)
		m.hub.PublishLog(jobID, "warn", fmt.Sprintf("Failed to send notification email: %v", err))
	}
}

func removeFromQueue(queues map[string][]string, owner, jobID string) bool {
	q := queues[owner]
	for i, id := range q {
		if id == jobID {
			q = append(q[:i], q[i+1:]...)
			if len(q) == 0 {
				delete(queues, owner)
			} else {
				queues[owner] = q
			}
			return true
		}
	}
	return false
}

func normalizeOwner(owner string) string {
	return strings.ToLower(strings.TrimSpace(owner))
}

func sameOwner(a, b string) bool {
	return normalizeOwner(a) == normalizeOwner(b)
}

func tallyCompletedItems(items []domain.JobItem) (processed, success, failed, noData, cacheHits int) {
	for _, item := range items {
		switch item.Status {
		case domain.JobItemStatusPending:
			continue
		case domain.JobItemStatusSuccess:
			processed++
			success++
		case domain.JobItemStatusFailed:
			processed++
			failed++
		case domain.JobItemStatusNoData:
			processed++
			noData++
		}
		if item.FromCache {
			cacheHits++
		}
	}
	return processed, success, failed, noData, cacheHits
}
