package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

type ListJobsFilter struct {
	OwnerUsername string
	Status        domain.JobStatus
	Limit         int
	Offset        int
}

const jobColumns = `
	id, owner_username, delivery_emails_json, status, source_filename, source_type,
	currency, selected_years_json, selected_categories_json, enrich_original,
	include_derived, force_fresh, email_settings_json, original_headers_json,
	total_rows, unique_companies, processed_count, success_count, failed_count,
	no_data_count, cache_hit_count, error_message, result_xlsx_path, created_at,
	started_at, completed_at, updated_at`

func (s *Store) CreateJob(ctx context.Context, job *domain.Job) error {
	job.OwnerUsername = normalizeOwner(job.OwnerUsername)
	if job.DeliveryEmails == nil {
		job.DeliveryEmails = []string{}
	}
	if job.SelectedYears == nil {
		job.SelectedYears = []int{}
	}
	if job.SelectedCategories == nil {
		job.SelectedCategories = []string{}
	}
	if job.OriginalHeaders == nil {
		job.OriginalHeaders = []string{}
	}
	if job.EmailSettings.Recipients == nil {
		job.EmailSettings.Recipients = []string{}
	}
	deliveryEmails, err := jsonValue(job.DeliveryEmails)
	if err != nil {
		return fmt.Errorf("marshal delivery emails: %w", err)
	}
	years, err := jsonValue(job.SelectedYears)
	if err != nil {
		return fmt.Errorf("marshal selected years: %w", err)
	}
	categories, err := jsonValue(job.SelectedCategories)
	if err != nil {
		return fmt.Errorf("marshal selected categories: %w", err)
	}
	emailSettings, err := jsonValue(job.EmailSettings)
	if err != nil {
		return fmt.Errorf("marshal email settings: %w", err)
	}
	headers, err := jsonValue(job.OriginalHeaders)
	if err != nil {
		return fmt.Errorf("marshal original headers: %w", err)
	}

	now := time.Now().UTC()
	if job.CreatedAt.IsZero() {
		job.CreatedAt = now
	} else {
		job.CreatedAt = job.CreatedAt.UTC()
	}
	if job.UpdatedAt.IsZero() {
		job.UpdatedAt = now
	} else {
		job.UpdatedAt = job.UpdatedAt.UTC()
	}

	_, err = s.db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, owner_username, delivery_emails_json, status, source_filename, source_type,
			currency, selected_years_json, selected_categories_json, enrich_original,
			include_derived, force_fresh, email_settings_json, original_headers_json,
			total_rows, unique_companies, processed_count, success_count, failed_count,
			no_data_count, cache_hit_count, error_message, result_xlsx_path, created_at,
			started_at, completed_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		job.ID, job.OwnerUsername, deliveryEmails, job.Status, job.SourceFilename, job.SourceType,
		job.Currency, years, categories, job.EnrichOriginal, job.IncludeDerived, job.ForceFresh,
		emailSettings, headers, job.TotalRows, job.UniqueCompanies, job.ProcessedCount,
		job.SuccessCount, job.FailedCount, job.NoDataCount, job.CacheHitCount,
		job.ErrorMessage, job.ResultXlsxPath, job.CreatedAt, nullableTime(job.StartedAt),
		nullableTime(job.CompletedAt), job.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert job: %w", err)
	}
	return nil
}

func (s *Store) GetJob(ctx context.Context, id string) (*domain.Job, error) {
	job, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get job: %w", err)
	}
	return job, nil
}

func (s *Store) ListJobsByOwner(ctx context.Context, filter ListJobsFilter) ([]domain.Job, int, error) {
	owner := normalizeOwner(filter.OwnerUsername)
	where := " WHERE owner_username = ?"
	args := []any{owner}
	if filter.Status != "" {
		where += " AND status = ?"
		args = append(args, filter.Status)
	}

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count jobs: %w", err)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = -1
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	pageArgs := append(append([]any(nil), args...), limit, offset)
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobColumns+` FROM jobs`+where+
		` ORDER BY created_at DESC LIMIT ? OFFSET ?`, pageArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]domain.Job, 0)
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan job: %w", err)
		}
		jobs = append(jobs, *job)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate jobs: %w", err)
	}
	return jobs, total, nil
}

func (s *Store) UpdateJobStatus(ctx context.Context, id string, status domain.JobStatus, errMsg string) error {
	now := time.Now().UTC()
	result, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET status = ?, error_message = ?, updated_at = ?,
			started_at = CASE WHEN ? AND started_at IS NULL THEN ? ELSE started_at END,
			completed_at = CASE WHEN ? THEN ? ELSE completed_at END
		WHERE id = ?`,
		status, errMsg, now, status == domain.JobStatusRunning, now, status.IsTerminal(), now, id,
	)
	if err != nil {
		return fmt.Errorf("update job status: %w", err)
	}
	return requireRowsAffected(result)
}

func (s *Store) UpdateJobProgress(ctx context.Context, id string, processed, success, failed, noData, cacheHits int) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET processed_count = ?, success_count = ?, failed_count = ?,
			no_data_count = ?, cache_hit_count = ?, updated_at = ? WHERE id = ?`,
		processed, success, failed, noData, cacheHits, time.Now().UTC(), id,
	)
	if err != nil {
		return fmt.Errorf("update job progress: %w", err)
	}
	return requireRowsAffected(result)
}

func (s *Store) UpdateJobResultPath(ctx context.Context, id, resultPath string) error {
	result, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET result_xlsx_path = ?, updated_at = ? WHERE id = ?`,
		resultPath, time.Now().UTC(), id,
	)
	if err != nil {
		return fmt.Errorf("update job result path: %w", err)
	}
	return requireRowsAffected(result)
}

func (s *Store) UpdateJobForceFresh(ctx context.Context, id string, forceFresh bool) error {
	result, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET force_fresh = ?, updated_at = ? WHERE id = ?`,
		forceFresh, time.Now().UTC(), id,
	)
	if err != nil {
		return fmt.Errorf("update job force_fresh: %w", err)
	}
	return requireRowsAffected(result)
}

func (s *Store) DeleteJob(ctx context.Context, id, ownerUsername string) error {
	result, err := s.db.ExecContext(ctx,
		`DELETE FROM jobs WHERE id = ? AND owner_username = ?`, id, normalizeOwner(ownerUsername),
	)
	if err != nil {
		return fmt.Errorf("delete job: %w", err)
	}
	return requireRowsAffected(result)
}

func (s *Store) MarkInterruptedJobs(ctx context.Context) (int64, error) {
	result, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET status = ?, updated_at = ?
		WHERE status IN (?, ?, ?)`,
		domain.JobStatusInterrupted, time.Now().UTC(),
		domain.JobStatusRunning, domain.JobStatusPaused, domain.JobStatusQueued,
	)
	if err != nil {
		return 0, fmt.Errorf("mark interrupted jobs: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count interrupted jobs: %w", err)
	}
	return count, nil
}

func (s *Store) GetNextQueuedJobForOwner(ctx context.Context, ownerUsername string) (*domain.Job, error) {
	job, err := scanJob(s.db.QueryRowContext(ctx,
		`SELECT `+jobColumns+` FROM jobs WHERE owner_username = ? AND status = ? ORDER BY created_at ASC LIMIT 1`,
		normalizeOwner(ownerUsername), domain.JobStatusQueued,
	))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get next queued job: %w", err)
	}
	return job, nil
}

func (s *Store) CreateJobItems(ctx context.Context, items []domain.JobItem) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin job item insert: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO job_items (
			job_id, row_index, mb, naziv, primary_identifier, identifier_type,
			original_row_json, status, company_url, internal_id, resolved_name,
			financials_json, ownership_json, network_json, error_message,
			warnings_json, from_cache, duration_ms, processed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare job item insert: %w", err)
	}
	defer stmt.Close()

	for i := range items {
		originalRow := items[i].OriginalRow
		if originalRow == nil {
			originalRow = map[string]string{}
			items[i].OriginalRow = originalRow
		}
		originalJSON, err := jsonValue(originalRow)
		if err != nil {
			return fmt.Errorf("marshal job item original row: %w", err)
		}
		warnings := items[i].Warnings
		if warnings == nil {
			warnings = []string{}
			items[i].Warnings = warnings
		}
		warningsJSON, err := jsonValue(warnings)
		if err != nil {
			return fmt.Errorf("marshal job item warnings: %w", err)
		}
		result, err := stmt.ExecContext(ctx,
			items[i].JobID, items[i].RowIndex, items[i].MB, items[i].Naziv,
			items[i].PrimaryIdentifier, items[i].IdentifierType, originalJSON,
			items[i].Status, items[i].CompanyURL, items[i].InternalID, items[i].ResolvedName,
			items[i].FinancialsJSON, items[i].OwnershipJSON, items[i].NetworkJSON,
			items[i].ErrorMessage, warningsJSON, items[i].FromCache, items[i].DurationMS,
			nullableTime(items[i].ProcessedAt),
		)
		if err != nil {
			return fmt.Errorf("insert job item at index %d: %w", i, err)
		}
		items[i].ID, err = result.LastInsertId()
		if err != nil {
			return fmt.Errorf("get inserted job item ID at index %d: %w", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit job item insert: %w", err)
	}
	return nil
}

func (s *Store) GetJobItems(ctx context.Context, jobID string) ([]domain.JobItem, error) {
	return s.listJobItems(ctx, jobID, "")
}

func (s *Store) GetPendingJobItems(ctx context.Context, jobID string) ([]domain.JobItem, error) {
	return s.listJobItems(ctx, jobID, string(domain.JobItemStatusPending))
}

func (s *Store) listJobItems(ctx context.Context, jobID, status string) ([]domain.JobItem, error) {
	query := `
		SELECT id, job_id, row_index, mb, naziv, primary_identifier, identifier_type,
			original_row_json, status, company_url, internal_id, resolved_name,
			financials_json, ownership_json, network_json, error_message, warnings_json,
			from_cache, duration_ms, processed_at
		FROM job_items WHERE job_id = ?`
	args := []any{jobID}
	if status != "" {
		query += ` AND status = ?`
		args = append(args, status)
	}
	query += ` ORDER BY row_index ASC`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list job items: %w", err)
	}
	defer rows.Close()

	items := make([]domain.JobItem, 0)
	for rows.Next() {
		var item domain.JobItem
		var originalJSON, warningsJSON string
		var processedAt sql.NullTime
		if err := rows.Scan(
			&item.ID, &item.JobID, &item.RowIndex, &item.MB, &item.Naziv,
			&item.PrimaryIdentifier, &item.IdentifierType, &originalJSON, &item.Status,
			&item.CompanyURL, &item.InternalID, &item.ResolvedName, &item.FinancialsJSON,
			&item.OwnershipJSON, &item.NetworkJSON, &item.ErrorMessage, &warningsJSON,
			&item.FromCache, &item.DurationMS, &processedAt,
		); err != nil {
			return nil, fmt.Errorf("scan job item: %w", err)
		}
		if err := json.Unmarshal([]byte(originalJSON), &item.OriginalRow); err != nil {
			return nil, fmt.Errorf("unmarshal job item original row: %w", err)
		}
		if err := json.Unmarshal([]byte(warningsJSON), &item.Warnings); err != nil {
			return nil, fmt.Errorf("unmarshal job item warnings: %w", err)
		}
		item.ProcessedAt = scannedTime(processedAt)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate job items: %w", err)
	}
	return items, nil
}

func (s *Store) UpdateJobItemResult(ctx context.Context, item *domain.JobItem) error {
	warnings := item.Warnings
	if warnings == nil {
		warnings = []string{}
		item.Warnings = warnings
	}
	warningsJSON, err := jsonValue(warnings)
	if err != nil {
		return fmt.Errorf("marshal job item warnings: %w", err)
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE job_items SET status = ?, company_url = ?, internal_id = ?, resolved_name = ?,
			financials_json = ?, ownership_json = ?, network_json = ?, error_message = ?,
			warnings_json = ?, from_cache = ?, duration_ms = ?, processed_at = ?
		WHERE id = ?`,
		item.Status, item.CompanyURL, item.InternalID, item.ResolvedName, item.FinancialsJSON,
		item.OwnershipJSON, item.NetworkJSON, item.ErrorMessage, warningsJSON, item.FromCache,
		item.DurationMS, nullableTime(item.ProcessedAt), item.ID,
	)
	if err != nil {
		return fmt.Errorf("update job item result: %w", err)
	}
	return requireRowsAffected(result)
}

func (s *Store) ResetFailedJobItems(ctx context.Context, jobID string) (int64, error) {
	result, err := s.db.ExecContext(ctx, `
		UPDATE job_items SET status = ?, error_message = '', processed_at = NULL
		WHERE job_id = ? AND status = ?`,
		domain.JobItemStatusPending, jobID, domain.JobItemStatusFailed,
	)
	if err != nil {
		return 0, fmt.Errorf("reset failed job items: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count reset job items: %w", err)
	}
	return count, nil
}

func scanJob(row interface{ Scan(...any) error }) (*domain.Job, error) {
	var job domain.Job
	var deliveryJSON, yearsJSON, categoriesJSON, settingsJSON, headersJSON string
	var startedAt, completedAt sql.NullTime
	err := row.Scan(
		&job.ID, &job.OwnerUsername, &deliveryJSON, &job.Status, &job.SourceFilename,
		&job.SourceType, &job.Currency, &yearsJSON, &categoriesJSON, &job.EnrichOriginal,
		&job.IncludeDerived, &job.ForceFresh, &settingsJSON, &headersJSON, &job.TotalRows,
		&job.UniqueCompanies, &job.ProcessedCount, &job.SuccessCount, &job.FailedCount,
		&job.NoDataCount, &job.CacheHitCount, &job.ErrorMessage, &job.ResultXlsxPath,
		&job.CreatedAt, &startedAt, &completedAt, &job.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	for _, field := range []struct {
		name string
		data string
		dest any
	}{
		{"delivery emails", deliveryJSON, &job.DeliveryEmails},
		{"selected years", yearsJSON, &job.SelectedYears},
		{"selected categories", categoriesJSON, &job.SelectedCategories},
		{"email settings", settingsJSON, &job.EmailSettings},
		{"original headers", headersJSON, &job.OriginalHeaders},
	} {
		if err := json.Unmarshal([]byte(field.data), field.dest); err != nil {
			return nil, fmt.Errorf("unmarshal %s: %w", field.name, err)
		}
	}
	job.CreatedAt = job.CreatedAt.UTC()
	job.UpdatedAt = job.UpdatedAt.UTC()
	job.StartedAt = scannedTime(startedAt)
	job.CompletedAt = scannedTime(completedAt)
	return &job, nil
}

func requireRowsAffected(result sql.Result) error {
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("get rows affected: %w", err)
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}
