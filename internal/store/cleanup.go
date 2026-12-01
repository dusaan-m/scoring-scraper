package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultCleanupInterval = 6 * time.Hour
	defaultTempTTL         = 24 * time.Hour
)

// CleanupOptions configures the background retention janitor.
type CleanupOptions struct {
	RetentionDays int
	DataDir       string
	TempTTL       time.Duration
	Interval      time.Duration
	Logger        *slog.Logger
	Now           func() time.Time
}

// CleanupResult reports the records and files removed by a cleanup pass.
type CleanupResult struct {
	DeletedJobs         int
	DeletedExportFiles  int
	DeletedTempFiles    int
	DeletedCacheEntries int
}

type expiredJobFile struct {
	id         string
	resultPath string
}

// CleanupExpired removes old inactive jobs, their exports, stale temporary
// uploads, orphaned exports, and expired company cache entries.
func (s *Store) CleanupExpired(ctx context.Context, opts CleanupOptions) (CleanupResult, error) {
	var result CleanupResult
	if opts.RetentionDays <= 0 {
		return result, nil
	}

	now := time.Now()
	if opts.Now != nil {
		now = opts.Now()
	}
	now = now.UTC()
	cutoff := now.Add(-time.Duration(opts.RetentionDays) * 24 * time.Hour)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, fmt.Errorf("begin cleanup transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT id, result_xlsx_path FROM jobs
		WHERE status NOT IN ('queued', 'running', 'paused')
			AND updated_at < ?
			AND COALESCE(completed_at, updated_at) < ?`, cutoff, cutoff)
	if err != nil {
		return result, fmt.Errorf("find expired jobs: %w", err)
	}
	expiredJobs := make([]expiredJobFile, 0)
	for rows.Next() {
		var job expiredJobFile
		if err := rows.Scan(&job.id, &job.resultPath); err != nil {
			rows.Close()
			return result, fmt.Errorf("scan expired job: %w", err)
		}
		expiredJobs = append(expiredJobs, job)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, fmt.Errorf("iterate expired jobs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return result, fmt.Errorf("close expired jobs: %w", err)
	}

	deleteResult, err := tx.ExecContext(ctx, `
		DELETE FROM jobs
		WHERE status NOT IN ('queued', 'running', 'paused')
			AND updated_at < ?
			AND COALESCE(completed_at, updated_at) < ?`, cutoff, cutoff)
	if err != nil {
		return result, fmt.Errorf("delete expired jobs: %w", err)
	}
	deletedJobs, err := deleteResult.RowsAffected()
	if err != nil {
		return result, fmt.Errorf("count deleted jobs: %w", err)
	}
	result.DeletedJobs = int(deletedJobs)

	cacheResult, err := tx.ExecContext(ctx, `DELETE FROM company_cache WHERE updated_at < ?`, cutoff)
	if err != nil {
		return result, fmt.Errorf("delete expired company cache: %w", err)
	}
	deletedCache, err := cacheResult.RowsAffected()
	if err != nil {
		return result, fmt.Errorf("count deleted company cache entries: %w", err)
	}
	result.DeletedCacheEntries = int(deletedCache)

	exportDir := ""
	if opts.DataDir != "" {
		exportDir = filepath.Join(opts.DataDir, "exports")
	}
	referencedFiles, err := remainingJobFiles(ctx, tx, exportDir)
	if err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("commit cleanup transaction: %w", err)
	}

	var cleanupErrors []error
	exportCandidates := make(map[string]struct{})
	for _, job := range expiredJobs {
		if job.resultPath != "" {
			exportCandidates[cleanAbsolutePath(job.resultPath)] = struct{}{}
		}
		if opts.DataDir != "" && safePathComponent(job.id) {
			exportCandidates[cleanAbsolutePath(filepath.Join(exportDir, job.id+".xlsx"))] = struct{}{}
			exportCandidates[cleanAbsolutePath(filepath.Join(exportDir, job.id+"_partial.xlsx"))] = struct{}{}
		}
	}
	for candidate := range exportCandidates {
		if _, referenced := referencedFiles[candidate]; referenced {
			continue
		}
		removed, err := removeRegularFile(candidate)
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("remove job export %q: %w", candidate, err))
			continue
		}
		if removed {
			result.DeletedExportFiles++
		}
	}

	if opts.DataDir != "" {
		if err := removeOrphanedExports(exportDir, cutoff, referencedFiles, &result); err != nil {
			cleanupErrors = append(cleanupErrors, err)
		}

		tempTTL := opts.TempTTL
		if tempTTL <= 0 {
			tempTTL = defaultTempTTL
		}
		tempCutoff := now.Add(-tempTTL)
		for _, dir := range []string{
			filepath.Join(opts.DataDir, "tmp"),
			filepath.Join(opts.DataDir, "uploads"),
		} {
			if err := removeOldRegularFiles(dir, tempCutoff, &result.DeletedTempFiles); err != nil {
				cleanupErrors = append(cleanupErrors, err)
			}
		}
	}
	if len(cleanupErrors) > 0 {
		return result, errors.Join(cleanupErrors...)
	}
	return result, nil
}

func remainingJobFiles(ctx context.Context, tx *sql.Tx, exportDir string) (map[string]struct{}, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, result_xlsx_path FROM jobs`)
	if err != nil {
		return nil, fmt.Errorf("find remaining job exports: %w", err)
	}
	defer rows.Close()

	referenced := make(map[string]struct{})
	for rows.Next() {
		var id, resultPath string
		if err := rows.Scan(&id, &resultPath); err != nil {
			return nil, fmt.Errorf("scan remaining job export: %w", err)
		}
		if exportDir != "" && safePathComponent(id) {
			referenced[cleanAbsolutePath(filepath.Join(exportDir, id+".xlsx"))] = struct{}{}
			referenced[cleanAbsolutePath(filepath.Join(exportDir, id+"_partial.xlsx"))] = struct{}{}
		}
		if resultPath != "" {
			referenced[cleanAbsolutePath(resultPath)] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate remaining job exports: %w", err)
	}
	return referenced, nil
}

func safePathComponent(value string) bool {
	return value != "" && value != "." && value != ".." &&
		filepath.Base(value) == value && !strings.ContainsAny(value, `/\`)
}

func cleanAbsolutePath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	return filepath.Clean(absolute)
}

func removeOrphanedExports(dir string, cutoff time.Time, referenced map[string]struct{}, result *CleanupResult) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read exports directory %q: %w", dir, err)
	}
	var cleanupErrors []error
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("inspect export %q: %w", filepath.Join(dir, entry.Name()), err))
			continue
		}
		if !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		path := cleanAbsolutePath(filepath.Join(dir, entry.Name()))
		if _, ok := referenced[path]; ok {
			continue
		}
		removed, err := removeRegularFile(path)
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("remove orphaned export %q: %w", path, err))
		} else if removed {
			result.DeletedExportFiles++
		}
	}
	return errors.Join(cleanupErrors...)
}

func removeOldRegularFiles(dir string, cutoff time.Time, count *int) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read temporary directory %q: %w", dir, err)
	}
	var cleanupErrors []error
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("inspect temporary file %q: %w", path, err))
			continue
		}
		if !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		removed, err := removeRegularFile(path)
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("remove temporary file %q: %w", path, err))
		} else if removed {
			(*count)++
		}
	}
	return errors.Join(cleanupErrors...)
}

func removeRegularFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// StartCleanupLoop starts a janitor that runs immediately and then periodically.
// The returned channel is closed when the loop exits.
func (s *Store) StartCleanupLoop(ctx context.Context, opts CleanupOptions) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		logger := opts.Logger
		if logger == nil {
			logger = slog.Default()
		}
		interval := opts.Interval
		if interval <= 0 {
			interval = defaultCleanupInterval
		}
		run := func() {
			result, err := s.CleanupExpired(ctx, opts)
			if err != nil {
				if errors.Is(err, context.Canceled) && ctx.Err() != nil {
					return
				}
				logger.ErrorContext(ctx, "cleanup pass failed",
					"error", err,
					"deleted_jobs", result.DeletedJobs,
					"deleted_export_files", result.DeletedExportFiles,
					"deleted_temp_files", result.DeletedTempFiles,
					"deleted_cache_entries", result.DeletedCacheEntries,
				)
				return
			}
			logger.InfoContext(ctx, "cleanup pass completed",
				"deleted_jobs", result.DeletedJobs,
				"deleted_export_files", result.DeletedExportFiles,
				"deleted_temp_files", result.DeletedTempFiles,
				"deleted_cache_entries", result.DeletedCacheEntries,
			)
		}

		run()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				run()
			}
		}
	}()
	return done
}
