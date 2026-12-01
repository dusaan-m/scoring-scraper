package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/email"
	"github.com/dusaan-m/scoring-scraper/internal/export"
	"github.com/dusaan-m/scoring-scraper/internal/input"
	"github.com/dusaan-m/scoring-scraper/internal/scraper"
	"github.com/dusaan-m/scoring-scraper/internal/store"
)

type workGroup struct {
	Key          string
	MB           string
	Naziv        string
	Query        string
	DisplayLabel string
	Items        []domain.JobItem
}

type jobProgressTracker struct {
	mu        sync.Mutex
	processed int
	success   int
	failed    int
	noData    int
	cacheHits int
}

type itemOutcome struct {
	status         domain.JobItemStatus
	companyURL     string
	internalID     string
	resolvedName   string
	financialsJSON string
	ownershipJSON  string
	networkJSON    string
	errorMessage   string
	warnings       []string
	fromCache      bool
	durationMS     int
}

func (m *Manager) runJob(runCtx context.Context, active *activeJob, creds Credentials) {
	defer active.cancel()

	persistCtx := context.Background()
	loadCtx, cancelLoad := context.WithTimeout(persistCtx, defaultPersistTimeout)
	job, err := m.store.GetJob(loadCtx, active.id)
	var allItems []domain.JobItem
	if err == nil {
		allItems, err = m.store.GetJobItems(loadCtx, active.id)
	}
	cancelLoad()
	if err != nil {
		m.logger.Error("failed to load job for execution", "job_id", active.id, "error", err)
		m.finalizeFatal(active, fmt.Errorf("load job: %w", err), 0)
		return
	}

	processed, success, failed, noData, cacheHits := tallyCompletedItems(allItems)
	progress := jobProgressTracker{
		processed: processed,
		success:   success,
		failed:    failed,
		noData:    noData,
		cacheHits: cacheHits,
	}

	active.stateMu.Lock()
	statusCtx, cancelStatus := context.WithTimeout(persistCtx, defaultPersistTimeout)
	err = m.store.UpdateJobProgress(statusCtx, job.ID, processed, success, failed, noData, cacheHits)
	reason, _ := active.currentStopReason()
	isPaused := active.pauseGate.IsPaused()
	if err == nil && reason == stopReasonNone {
		initialStatus := domain.JobStatusRunning
		if isPaused {
			initialStatus = domain.JobStatusPaused
		}
		err = m.store.UpdateJobStatus(statusCtx, job.ID, initialStatus, "")
	}
	cancelStatus()
	if err != nil {
		active.stateMu.Unlock()
		m.logger.Error("failed to mark job running", "job_id", job.ID, "error", err)
		m.finalizeFatal(active, fmt.Errorf("mark job running: %w", err), processed)
		return
	}

	if reason == stopReasonNone {
		initialStatus := domain.JobStatusRunning
		if isPaused {
			initialStatus = domain.JobStatusPaused
		}
		m.hub.InitJob(
			job.ID,
			initialStatus,
			job.TotalRows,
			job.UniqueCompanies,
			processed,
			success,
			failed,
			noData,
			cacheHits,
		)
		if isPaused {
			m.hub.MarkPaused(job.ID, "Job paused")
		} else {
			m.hub.MarkRunning(job.ID)
			m.hub.PublishStatus(job.ID, domain.JobStatusRunning, "Job started")
		}
	} else {
		m.hub.InitJob(
			job.ID,
			job.Status,
			job.TotalRows,
			job.UniqueCompanies,
			processed,
			success,
			failed,
			noData,
			cacheHits,
		)
	}
	active.stateMu.Unlock()

	groups := buildPendingWorkGroups(allItems)
	needSkraceni := domain.RequiresSkraceni(job.SelectedCategories)
	needKompletni := domain.RequiresKompletni(job.SelectedCategories)
	needNetwork := domain.RequiresNetwork(job.SelectedCategories)
	if !needSkraceni && !needKompletni && !needNetwork {
		needSkraceni = true
	}

	var (
		loginMu  sync.Mutex
		client   ScraperClient
		loggedIn bool
	)
	ensureLoggedIn := func(ctx context.Context) (ScraperClient, error) {
		loginMu.Lock()
		defer loginMu.Unlock()
		if loggedIn && client != nil {
			return client, nil
		}
		if client == nil {
			created, err := m.clientFactory(creds.Username, creds.Password)
			if err != nil {
				return nil, err
			}
			client = created
		}
		if err := client.Login(ctx); err != nil {
			return nil, err
		}
		loggedIn = true
		return client, nil
	}

	triggerFatal := func(fatalErr error) {
		active.requestStop(stopReasonFatal, fatalErr)
		active.cancel()
	}

	if len(groups) > 0 && runCtx.Err() == nil {
		groupCh := make(chan workGroup, len(groups))
		for _, g := range groups {
			groupCh <- g
		}
		close(groupCh)

		workerCount := m.workersPerJob
		if workerCount > len(groups) {
			workerCount = len(groups)
		}

		var workersWG sync.WaitGroup
		for i := 0; i < workerCount; i++ {
			workersWG.Add(1)
			go func() {
				defer workersWG.Done()
				for {
					if err := active.pauseGate.Wait(runCtx); err != nil {
						return
					}
					select {
					case <-runCtx.Done():
						return
					case g, ok := <-groupCh:
						if !ok {
							return
						}
						if err := active.pauseGate.Wait(runCtx); err != nil {
							return
						}
						select {
						case m.globalSem <- struct{}{}:
						case <-runCtx.Done():
							return
						}
						func(group workGroup) {
							defer func() { <-m.globalSem }()
							if runCtx.Err() != nil {
								return
							}
							m.processWorkGroup(
								runCtx,
								job,
								group,
								needSkraceni,
								needKompletni,
								needNetwork,
								ensureLoggedIn,
								triggerFatal,
								&progress,
							)
						}(g)
					}
				}
			}()
		}
		workersWG.Wait()
	}

	reason, fatalErr := active.currentStopReason()
	progress.mu.Lock()
	processedNow := progress.processed
	progress.mu.Unlock()

	switch reason {
	case stopReasonShutdown:
		m.finalizeInterrupted(active)
	case stopReasonFatal:
		m.finalizeFatal(active, fatalErr, processedNow)
	case stopReasonCancel:
		m.finalizeCancelled(active, processedNow)
	default:
		m.finalizeCompleted(active)
	}
}

func (m *Manager) processWorkGroup(
	runCtx context.Context,
	job *domain.Job,
	group workGroup,
	needSkraceni, needKompletni, needNetwork bool,
	ensureLoggedIn func(context.Context) (ScraperClient, error),
	triggerFatal func(error),
	progress *jobProgressTracker,
) {
	started := m.now()
	m.hub.SetActiveCompany(job.ID, group.Key, group.DisplayLabel)
	defer m.hub.ClearActiveCompany(job.ID, group.Key)

	var (
		skraceniTable  domain.FinancialTable
		kompletniTable domain.FinancialTable
		networkData    *domain.NetworkData
		companyURL     string
		internalID     string
		resolvedName   string
		warnings       []string
		fromCache      bool

		haveSkraceni  = !needSkraceni
		haveKompletni = !needKompletni
		haveNetwork   = !needNetwork
	)

	if !job.ForceFresh && group.MB != "" {
		cached, err := m.store.GetCachedCompany(runCtx, group.MB, job.Currency)
		if err == nil && cached != nil {
			companyURL = cached.CompanyURL
			internalID = cached.InternalID
			resolvedName = cached.ResolvedName
			now := m.now().UTC()
			finFresh := store.IsFinancialsFresh(cached, m.financialsCacheTTL, now)
			ownFresh := store.IsOwnershipFresh(cached, m.ownershipCacheTTL, now)

			if needSkraceni && finFresh && strings.TrimSpace(cached.SkraceniJSON) != "" {
				var table domain.FinancialTable
				if err := json.Unmarshal([]byte(cached.SkraceniJSON), &table); err == nil {
					skraceniTable = table
					haveSkraceni = true
				}
			}
			if needKompletni && finFresh && strings.TrimSpace(cached.KompletniJSON) != "" {
				var table domain.FinancialTable
				if err := json.Unmarshal([]byte(cached.KompletniJSON), &table); err == nil {
					kompletniTable = table
					haveKompletni = true
				}
			}
			if needNetwork && ownFresh {
				if strings.TrimSpace(cached.NetworkJSON) != "" {
					var nd domain.NetworkData
					if err := json.Unmarshal([]byte(cached.NetworkJSON), &nd); err == nil {
						networkData = &nd
						haveNetwork = true
					}
				} else if strings.TrimSpace(cached.OwnershipJSON) != "" {
					var owners []domain.Owner
					if err := json.Unmarshal([]byte(cached.OwnershipJSON), &owners); err == nil {
						networkData = &domain.NetworkData{Owners: owners}
						haveNetwork = true
					}
				}
			}
		}
	}

	needLive := !haveSkraceni || !haveKompletni || !haveNetwork
	if !needLive {
		fromCache = true
	} else {
		if strings.TrimSpace(group.Query) == "" {
			m.commitWorkGroupOutcome(job, group, itemOutcome{
				status:       domain.JobItemStatusFailed,
				errorMessage: "missing company identifier",
				durationMS:   elapsedMillis(started, m.now()),
			}, progress)
			return
		}

		client, err := ensureLoggedIn(runCtx)
		if err != nil {
			if runCtx.Err() != nil {
				return
			}
			triggerFatal(fmt.Errorf("scoring.rs login failed: %w", err))
			return
		}

		fetchSkraceni := needSkraceni && !haveSkraceni
		fetchKompletni := needKompletni && !haveKompletni
		fetchNetwork := needNetwork && !haveNetwork

		scrapeRes, err := client.ScrapeCompany(runCtx, scraper.ScrapeRequest{
			Query:          group.Query,
			Currency:       job.Currency,
			FetchSkraceni:  fetchSkraceni,
			FetchKompletni: fetchKompletni,
			FetchNetwork:   fetchNetwork,
		})
		if err != nil {
			if errors.Is(err, scraper.ErrInvalidCredentials) {
				triggerFatal(err)
				return
			}
			if runCtx.Err() != nil {
				return
			}
			m.commitWorkGroupOutcome(job, group, itemOutcome{
				status:       domain.JobItemStatusFailed,
				errorMessage: domain.FormatIssueReason(err.Error()),
				durationMS:   elapsedMillis(started, m.now()),
			}, progress)
			return
		}

		companyURL = firstNonEmpty(scrapeRes.Search.CompanyURL, companyURL)
		internalID = firstNonEmpty(scrapeRes.Search.InternalID, internalID)
		resolvedName = firstNonEmpty(scrapeRes.Search.ResolvedName, scrapeRes.Search.FullName, resolvedName)
		if fetchSkraceni {
			skraceniTable = scrapeRes.Skraceni
		}
		if fetchKompletni {
			kompletniTable = scrapeRes.Kompletni
		}
		if fetchNetwork {
			networkData = scrapeRes.Network
		}
		warnings = append(warnings, scrapeRes.Warnings...)

		cacheMB := firstNonEmpty(group.MB, input.NormalizeMB(scrapeRes.Search.MB))
		if cacheMB != "" {
			m.upsertCompanyCache(
				cacheMB, job.Currency, companyURL, internalID, resolvedName,
				fetchSkraceni, skraceniTable,
				fetchKompletni, kompletniTable,
				fetchNetwork, networkData,
			)
		}
	}

	mergedFinancials := scraper.MergeFinancialTables(skraceniTable, kompletniTable)
	var financialsJSON string
	if len(mergedFinancials) > 0 {
		if encoded, err := json.Marshal(mergedFinancials); err == nil {
			financialsJSON = string(encoded)
		}
	}
	networkJSON, ownershipJSON := marshalItemNetwork(networkData)

	status := domain.JobItemStatusNoData
	if len(mergedFinancials) > 0 {
		status = domain.JobItemStatusSuccess
	} else if !needSkraceni && !needKompletni && needNetwork && networkData != nil {
		status = domain.JobItemStatusSuccess
	}

	m.commitWorkGroupOutcome(job, group, itemOutcome{
		status:         status,
		companyURL:     companyURL,
		internalID:     internalID,
		resolvedName:   resolvedName,
		financialsJSON: financialsJSON,
		ownershipJSON:  ownershipJSON,
		networkJSON:    networkJSON,
		warnings:       warnings,
		fromCache:      fromCache,
		durationMS:     elapsedMillis(started, m.now()),
	}, progress)
}

func (m *Manager) upsertCompanyCache(
	mb, currency, companyURL, internalID, resolvedName string,
	fetchedSkraceni bool, skraceni domain.FinancialTable,
	fetchedKompletni bool, kompletni domain.FinancialTable,
	fetchedNetwork bool, network *domain.NetworkData,
) {
	now := m.now().UTC()
	entry := domain.CachedCompany{
		MB:           mb,
		Currency:     currency,
		InternalID:   internalID,
		CompanyURL:   companyURL,
		ResolvedName: resolvedName,
		UpdatedAt:    now,
	}
	if fetchedSkraceni {
		entry.SkraceniJSON = marshalFinancialTableOrEmpty(skraceni)
	}
	if fetchedKompletni {
		entry.KompletniJSON = marshalFinancialTableOrEmpty(kompletni)
	}
	if fetchedSkraceni || fetchedKompletni {
		t := now
		entry.FinancialsFetchedAt = &t
	}
	if fetchedNetwork {
		entry.NetworkJSON, entry.OwnershipJSON = marshalItemNetwork(network)
		if entry.NetworkJSON == "" {
			entry.NetworkJSON = "{}"
		}
		if entry.OwnershipJSON == "" {
			entry.OwnershipJSON = "[]"
		}
		t := now
		entry.OwnershipFetchedAt = &t
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultPersistTimeout)
	defer cancel()
	if err := m.store.UpsertCachedCompany(ctx, &entry); err != nil {
		m.logger.Warn("failed to upsert company cache", "mb", mb, "currency", currency, "error", err)
	}
}

func (m *Manager) commitWorkGroupOutcome(
	job *domain.Job,
	group workGroup,
	outcome itemOutcome,
	progress *jobProgressTracker,
) {
	progress.mu.Lock()
	defer progress.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), defaultPersistTimeout)
	defer cancel()

	m.hub.ClearActiveCompany(job.ID, group.Key)

	processedAt := m.now().UTC()
	for _, baseItem := range group.Items {
		item := baseItem
		item.Status = outcome.status
		item.CompanyURL = outcome.companyURL
		item.InternalID = outcome.internalID
		item.ResolvedName = outcome.resolvedName
		item.FinancialsJSON = outcome.financialsJSON
		item.OwnershipJSON = outcome.ownershipJSON
		item.NetworkJSON = outcome.networkJSON
		item.ErrorMessage = outcome.errorMessage
		item.Warnings = append([]string(nil), outcome.warnings...)
		item.FromCache = outcome.fromCache
		item.DurationMS = outcome.durationMS
		item.ProcessedAt = &processedAt

		if err := m.store.UpdateJobItemResult(ctx, &item); err != nil {
			m.logger.Error("failed to persist job item result", "job_id", job.ID, "row_index", item.RowIndex, "error", err)
		}

		progress.processed++
		switch outcome.status {
		case domain.JobItemStatusSuccess:
			progress.success++
		case domain.JobItemStatusFailed:
			progress.failed++
		case domain.JobItemStatusNoData:
			progress.noData++
		}
		if outcome.fromCache {
			progress.cacheHits++
		}

		m.hub.RecordItemDone(
			job.ID,
			ItemEvent{
				RowIndex:     item.RowIndex,
				MB:           item.MB,
				Naziv:        item.Naziv,
				ResolvedName: item.ResolvedName,
				Status:       item.Status,
				FromCache:    item.FromCache,
				DurationMS:   item.DurationMS,
				ErrorMessage: domain.FormatItemIssues(item.ErrorMessage, item.Warnings),
			},
			progress.processed,
			job.TotalRows,
			progress.success,
			progress.failed,
			progress.noData,
			progress.cacheHits,
		)
	}

	if err := m.store.UpdateJobProgress(
		ctx,
		job.ID,
		progress.processed,
		progress.success,
		progress.failed,
		progress.noData,
		progress.cacheHits,
	); err != nil {
		m.logger.Error("failed to persist job progress", "job_id", job.ID, "error", err)
	}
}

func (m *Manager) finalizeCompleted(active *activeJob) {
	ctx, cancel := context.WithTimeout(context.Background(), defaultPersistTimeout)
	defer cancel()

	job, err := m.store.GetJob(ctx, active.id)
	if err != nil {
		m.finalizeFatal(active, fmt.Errorf("reload completed job: %w", err), 0)
		return
	}
	items, err := m.store.GetJobItems(ctx, active.id)
	if err != nil {
		m.finalizeFatal(active, fmt.Errorf("reload completed items: %w", err), job.ProcessedCount)
		return
	}

	exportPath := m.fullExportPath(active.id)
	if err := export.ExportToFile(exportPath, *job, items, m.now().UTC()); err != nil {
		m.finalizeFatal(active, fmt.Errorf("export workbook: %w", err), job.ProcessedCount)
		return
	}
	if err := m.store.UpdateJobResultPath(ctx, active.id, exportPath); err != nil {
		m.finalizeFatal(active, fmt.Errorf("save workbook path: %w", err), job.ProcessedCount)
		return
	}
	if err := m.store.UpdateJobStatus(ctx, active.id, domain.JobStatusCompleted, ""); err != nil {
		m.logger.Error("failed to mark job completed", "job_id", active.id, "error", err)
	}

	m.wipeCredentials(active.id)
	m.notifyStatus(ctx, active.id, email.StatusSuccess)
	m.hub.MarkTerminal(active.id, domain.JobStatusCompleted, "Job completed")
	m.finishJob(active, true)
}

func (m *Manager) finalizeCancelled(active *activeJob, processed int) {
	ctx, cancel := context.WithTimeout(context.Background(), defaultPersistTimeout)
	defer cancel()

	if processed > 0 {
		m.exportPartialWorkbook(ctx, active.id)
	}
	if err := m.store.UpdateJobStatus(ctx, active.id, domain.JobStatusCancelled, "Job cancelled"); err != nil {
		m.logger.Error("failed to mark job cancelled", "job_id", active.id, "error", err)
	}
	m.wipeCredentials(active.id)
	m.notifyStatus(ctx, active.id, email.StatusCancelled)
	m.hub.MarkTerminal(active.id, domain.JobStatusCancelled, "Job cancelled")
	m.finishJob(active, true)
}

func (m *Manager) finalizeFatal(active *activeJob, fatalErr error, processed int) {
	ctx, cancel := context.WithTimeout(context.Background(), defaultPersistTimeout)
	defer cancel()

	msg := "job failed"
	if fatalErr != nil {
		msg = fatalErr.Error()
	}
	if processed > 0 {
		m.exportPartialWorkbook(ctx, active.id)
	}
	if err := m.store.UpdateJobStatus(ctx, active.id, domain.JobStatusFailed, msg); err != nil {
		m.logger.Error("failed to mark job failed", "job_id", active.id, "error", err)
	}
	m.wipeCredentials(active.id)
	m.notifyStatus(ctx, active.id, email.StatusFailure)
	m.hub.MarkTerminal(active.id, domain.JobStatusFailed, msg)
	m.finishJob(active, true)
}

func (m *Manager) finalizeInterrupted(active *activeJob) {
	ctx, cancel := context.WithTimeout(context.Background(), defaultPersistTimeout)
	defer cancel()

	const msg = "interrupted by server shutdown"
	if err := m.store.UpdateJobStatus(ctx, active.id, domain.JobStatusInterrupted, msg); err != nil {
		m.logger.Error("failed to mark job interrupted", "job_id", active.id, "error", err)
	}
	m.wipeCredentials(active.id)
	m.hub.MarkTerminal(active.id, domain.JobStatusInterrupted, msg)
	m.finishJob(active, false)
}

func (m *Manager) exportPartialWorkbook(ctx context.Context, jobID string) {
	job, err := m.store.GetJob(ctx, jobID)
	if err != nil {
		m.logger.Warn("failed to load job for partial export", "job_id", jobID, "error", err)
		return
	}
	items, err := m.store.GetJobItems(ctx, jobID)
	if err != nil {
		m.logger.Warn("failed to load job items for partial export", "job_id", jobID, "error", err)
		return
	}
	partialPath := m.partialExportPath(jobID)
	if err := export.ExportToFile(partialPath, *job, items, m.now().UTC()); err != nil {
		m.logger.Warn("failed to export partial workbook", "job_id", jobID, "error", err)
		return
	}
	if err := m.store.UpdateJobResultPath(ctx, jobID, partialPath); err != nil {
		m.logger.Warn("failed to update partial workbook path", "job_id", jobID, "error", err)
	}
}

func buildPendingWorkGroups(items []domain.JobItem) []workGroup {
	groups := make([]workGroup, 0, len(items))
	indexByKey := make(map[string]int, len(items))

	for _, item := range items {
		if item.Status != domain.JobItemStatusPending {
			continue
		}
		normMB := input.NormalizeMB(item.MB)
		key, idType := input.CanonicalDedupKey(item.MB, item.Naziv)
		var groupKey string
		if key != "" {
			groupKey = idType + "\x00" + key
		} else {
			groupKey = fmt.Sprintf("row:%d", item.RowIndex)
		}

		idx, exists := indexByKey[groupKey]
		if !exists {
			query := firstNonEmpty(normMB, strings.TrimSpace(item.Naziv), strings.TrimSpace(item.PrimaryIdentifier))
			label := displayCompanyLabel(normMB, item.Naziv, item.PrimaryIdentifier, groupKey)
			idx = len(groups)
			indexByKey[groupKey] = idx
			groups = append(groups, workGroup{
				Key:          groupKey,
				MB:           normMB,
				Naziv:        strings.TrimSpace(item.Naziv),
				Query:        query,
				DisplayLabel: label,
			})
		}
		groups[idx].Items = append(groups[idx].Items, item)
	}
	return groups
}

func displayCompanyLabel(mb, naziv, primaryID, fallback string) string {
	mb = strings.TrimSpace(mb)
	naziv = strings.TrimSpace(naziv)
	switch {
	case naziv != "" && mb != "":
		return fmt.Sprintf("%s (%s)", naziv, mb)
	case mb != "":
		return mb
	case naziv != "":
		return naziv
	case strings.TrimSpace(primaryID) != "":
		return strings.TrimSpace(primaryID)
	default:
		return fallback
	}
}

func marshalFinancialTableOrEmpty(table domain.FinancialTable) string {
	if len(table) == 0 {
		return "{}"
	}
	encoded, err := json.Marshal(table)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func marshalItemNetwork(network *domain.NetworkData) (networkJSON, ownershipJSON string) {
	if network == nil {
		return "", ""
	}
	if encoded, err := json.Marshal(network); err == nil {
		networkJSON = string(encoded)
	}
	owners := network.Owners
	if owners == nil {
		owners = []domain.Owner{}
	}
	if encoded, err := json.Marshal(owners); err == nil {
		ownershipJSON = string(encoded)
	}
	return networkJSON, ownershipJSON
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func elapsedMillis(started, ended time.Time) int {
	ms := int(ended.Sub(started).Milliseconds())
	if ms < 0 {
		return 0
	}
	return ms
}
