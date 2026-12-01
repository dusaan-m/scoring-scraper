package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

func TestCleanupExpiredDeletesOldTerminalJobsAndExports(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	dataDir := t.TempDir()
	exportDir := filepath.Join(dataDir, "exports")
	if err := os.MkdirAll(exportDir, 0o755); err != nil {
		t.Fatal(err)
	}

	statuses := []domain.JobStatus{
		domain.JobStatusCompleted,
		domain.JobStatusFailed,
		domain.JobStatusCancelled,
		domain.JobStatusInterrupted,
	}
	for i, status := range statuses {
		id := "old-" + string(rune('a'+i))
		createTestJob(t, s, id, "owner", status, now.Add(-40*24*time.Hour))
		resultPath := filepath.Join(exportDir, id+"-result.xlsx")
		setCleanupJobResult(t, s, id, resultPath, now.Add(-40*24*time.Hour))
		insertCleanupJobItem(t, s, id)
		for _, path := range []string{
			filepath.Join(exportDir, id+".xlsx"),
			filepath.Join(exportDir, id+"_partial.xlsx"),
			resultPath,
		} {
			writeCleanupFile(t, path, now.Add(-40*24*time.Hour))
		}
	}

	result, err := s.CleanupExpired(ctx, CleanupOptions{
		RetentionDays: 30,
		DataDir:       dataDir,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.DeletedJobs != len(statuses) || result.DeletedExportFiles != len(statuses)*3 {
		t.Fatalf("cleanup result = %+v, want %d jobs and %d exports deleted",
			result, len(statuses), len(statuses)*3)
	}
	var itemCount int
	if err := s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM job_items`).Scan(&itemCount); err != nil {
		t.Fatal(err)
	}
	if itemCount != 0 {
		t.Fatalf("job_items remaining after cascades = %d, want 0", itemCount)
	}
	for i := range statuses {
		id := "old-" + string(rune('a'+i))
		if _, err := s.GetJob(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetJob(%q) error = %v, want ErrNotFound", id, err)
		}
		for _, path := range []string{
			filepath.Join(exportDir, id+".xlsx"),
			filepath.Join(exportDir, id+"_partial.xlsx"),
			filepath.Join(exportDir, id+"-result.xlsx"),
		} {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("export %q still exists or stat failed: %v", path, err)
			}
		}
	}
}

func TestCleanupExpiredPreservesRecentAndActiveJobs(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	dataDir := t.TempDir()

	createTestJob(t, s, "recent", "owner", domain.JobStatusCompleted, now.Add(-time.Hour))
	setCleanupJobResult(t, s, "recent", "", now.Add(-time.Hour))

	createTestJob(t, s, "recently-touched", "owner", domain.JobStatusFailed, now.Add(-40*24*time.Hour))
	if _, err := s.DB().ExecContext(ctx,
		`UPDATE jobs SET completed_at = ?, updated_at = ? WHERE id = ?`,
		now.Add(-40*24*time.Hour), now.Add(-time.Hour), "recently-touched"); err != nil {
		t.Fatal(err)
	}

	for _, status := range []domain.JobStatus{
		domain.JobStatusQueued,
		domain.JobStatusRunning,
		domain.JobStatusPaused,
	} {
		id := "active-" + string(status)
		createTestJob(t, s, id, "owner", status, now.Add(-60*24*time.Hour))
		setCleanupJobResult(t, s, id, "", now.Add(-60*24*time.Hour))
	}

	result, err := s.CleanupExpired(ctx, CleanupOptions{
		RetentionDays: 30,
		DataDir:       dataDir,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.DeletedJobs != 0 {
		t.Fatalf("deleted jobs = %d, want 0", result.DeletedJobs)
	}
	for _, id := range []string{"recent", "recently-touched", "active-queued", "active-running", "active-paused"} {
		if _, err := s.GetJob(ctx, id); err != nil {
			t.Errorf("GetJob(%q): %v", id, err)
		}
	}
}

func TestCleanupExpiredRemovesOrphanExportsAndStaleTemporaryFiles(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	dataDir := t.TempDir()
	exportDir := filepath.Join(dataDir, "exports")
	tmpDir := filepath.Join(dataDir, "tmp")
	uploadsDir := filepath.Join(dataDir, "uploads")
	for _, dir := range []string{exportDir, tmpDir, uploadsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	createTestJob(t, s, "kept", "owner", domain.JobStatusQueued, now)
	referencedExport := filepath.Join(exportDir, "custom-name.xlsx")
	setCleanupJobResult(t, s, "kept", referencedExport, now)

	oldOrphan := filepath.Join(exportDir, "orphan.xlsx")
	oldStandardReference := filepath.Join(exportDir, "kept.xlsx")
	oldResultReference := referencedExport
	recentOrphan := filepath.Join(exportDir, "recent.xlsx")
	for _, path := range []string{oldOrphan, oldStandardReference, oldResultReference} {
		writeCleanupFile(t, path, now.Add(-40*24*time.Hour))
	}
	writeCleanupFile(t, recentOrphan, now.Add(-time.Hour))
	oldExportDir := filepath.Join(exportDir, "old-directory")
	if err := os.Mkdir(oldExportDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(oldExportDir, now.Add(-40*24*time.Hour), now.Add(-40*24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	oldTemp := filepath.Join(tmpDir, "old-upload.tmp")
	recentTemp := filepath.Join(tmpDir, "recent-upload.tmp")
	oldUpload := filepath.Join(uploadsDir, "old-upload.csv")
	writeCleanupFile(t, oldTemp, now.Add(-3*time.Hour))
	writeCleanupFile(t, recentTemp, now.Add(-time.Hour))
	writeCleanupFile(t, oldUpload, now.Add(-3*time.Hour))

	result, err := s.CleanupExpired(ctx, CleanupOptions{
		RetentionDays: 30,
		DataDir:       dataDir,
		TempTTL:       2 * time.Hour,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.DeletedExportFiles != 1 || result.DeletedTempFiles != 2 {
		t.Fatalf("cleanup result = %+v, want one orphan export and two temp files", result)
	}
	for _, path := range []string{oldOrphan, oldTemp, oldUpload} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stale file %q still exists or stat failed: %v", path, err)
		}
	}
	for _, path := range []string{oldStandardReference, oldResultReference, recentOrphan, recentTemp, oldExportDir} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("referenced, recent, or non-file path %q was removed: %v", path, err)
		}
	}
}

func TestCleanupExpiredPrunesStaleCompanyCache(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	old := &domain.CachedCompany{MB: "old", Currency: "EUR", UpdatedAt: now.Add(-31 * 24 * time.Hour)}
	fresh := &domain.CachedCompany{MB: "fresh", Currency: "EUR", UpdatedAt: now.Add(-time.Hour)}
	for _, company := range []*domain.CachedCompany{old, fresh} {
		if err := s.UpsertCachedCompany(ctx, company); err != nil {
			t.Fatal(err)
		}
	}

	result, err := s.CleanupExpired(ctx, CleanupOptions{
		RetentionDays: 30,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.DeletedCacheEntries != 1 {
		t.Fatalf("deleted cache entries = %d, want 1", result.DeletedCacheEntries)
	}
	if _, err := s.GetCachedCompany(ctx, "old", "EUR"); !errors.Is(err, ErrNotFound) {
		t.Errorf("old cache lookup error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetCachedCompany(ctx, "fresh", "EUR"); err != nil {
		t.Errorf("fresh cache entry was removed: %v", err)
	}
}

func TestCleanupExpiredDisabledWhenRetentionIsNonpositive(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	createTestJob(t, s, "old", "owner", domain.JobStatusCompleted, now.Add(-60*24*time.Hour))
	dataDir := t.TempDir()
	stale := filepath.Join(dataDir, "tmp", "stale.tmp")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCleanupFile(t, stale, now.Add(-60*24*time.Hour))

	for _, retentionDays := range []int{0, -1} {
		result, err := s.CleanupExpired(ctx, CleanupOptions{
			RetentionDays: retentionDays,
			DataDir:       dataDir,
			Now:           func() time.Time { return now },
		})
		if err != nil || result != (CleanupResult{}) {
			t.Fatalf("CleanupExpired retention=%d = %+v, %v; want zero result, nil", retentionDays, result, err)
		}
	}
	if _, err := s.GetJob(ctx, "old"); err != nil {
		t.Errorf("disabled cleanup removed old job: %v", err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Errorf("disabled cleanup removed temp file: %v", err)
	}
}

func TestStartCleanupLoopRunsImmediatelyAndStopsOnCancellation(t *testing.T) {
	s := testStore(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	createTestJob(t, s, "expired", "owner", domain.JobStatusCompleted, now.Add(-60*24*time.Hour))
	ctx, cancel := context.WithCancel(context.Background())
	done := s.StartCleanupLoop(ctx, CleanupOptions{
		RetentionDays: 30,
		Interval:      time.Hour,
		Now:           func() time.Time { return now },
	})

	deadline := time.After(5 * time.Second)
	for {
		_, err := s.GetJob(context.Background(), "expired")
		if errors.Is(err, ErrNotFound) {
			break
		}
		if err != nil {
			cancel()
			t.Fatalf("GetJob while waiting for cleanup loop: %v", err)
		}
		select {
		case <-deadline:
			cancel()
			t.Fatal("cleanup loop did not run immediately")
		case <-time.After(10 * time.Millisecond):
		}
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup loop did not stop after context cancellation")
	}
}

func setCleanupJobResult(t *testing.T, s *Store, id, path string, completedAt time.Time) {
	t.Helper()
	if _, err := s.DB().ExecContext(context.Background(),
		`UPDATE jobs SET result_xlsx_path = ?, completed_at = ? WHERE id = ?`,
		path, completedAt, id); err != nil {
		t.Fatal(err)
	}
}

func insertCleanupJobItem(t *testing.T, s *Store, jobID string) {
	t.Helper()
	if _, err := s.DB().ExecContext(context.Background(),
		`INSERT INTO job_items (job_id, row_index, status) VALUES (?, 0, 'pending')`, jobID); err != nil {
		t.Fatal(err)
	}
}

func writeCleanupFile(t *testing.T, path string, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("cleanup test"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatal(err)
	}
}
