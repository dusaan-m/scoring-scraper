package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return s
}

func createTestJob(t *testing.T, s *Store, id, owner string, status domain.JobStatus, created time.Time) {
	t.Helper()
	job := &domain.Job{
		ID: id, OwnerUsername: owner, Status: status, Currency: domain.CurrencyEUR,
		CreatedAt: created, UpdatedAt: created,
	}
	if err := s.CreateJob(context.Background(), job); err != nil {
		t.Fatalf("create job %q: %v", id, err)
	}
}

func TestJobsCRUDPaginationAndOwnerIsolation(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	createTestJob(t, s, "job-1", " Alice ", domain.JobStatusQueued, base)
	createTestJob(t, s, "job-2", "alice", domain.JobStatusCompleted, base.Add(time.Hour))
	createTestJob(t, s, "job-other", "bob", domain.JobStatusCompleted, base.Add(2*time.Hour))

	job, err := s.GetJob(ctx, "job-1")
	if err != nil {
		t.Fatal(err)
	}
	if job.OwnerUsername != "alice" || !reflect.DeepEqual(job.DeliveryEmails, []string{}) ||
		!reflect.DeepEqual(job.SelectedYears, []int{}) ||
		!reflect.DeepEqual(job.SelectedCategories, []string{}) ||
		!reflect.DeepEqual(job.OriginalHeaders, []string{}) ||
		!reflect.DeepEqual(job.EmailSettings.Recipients, []string{}) {
		t.Fatalf("job normalization/default arrays not persisted: %+v", job)
	}
	if job.CreatedAt.Location() != time.UTC || job.UpdatedAt.Location() != time.UTC {
		t.Fatalf("job timestamps are not UTC: created=%v updated=%v", job.CreatedAt, job.UpdatedAt)
	}
	if _, err := s.GetJob(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetJob missing error = %v, want ErrNotFound", err)
	}

	page, total, err := s.ListJobsByOwner(ctx, ListJobsFilter{
		OwnerUsername: " ALICE ", Limit: 1, Offset: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(page) != 1 || page[0].ID != "job-1" {
		t.Fatalf("pagination returned jobs=%v total=%d", jobIDs(page), total)
	}
	filtered, total, err := s.ListJobsByOwner(ctx, ListJobsFilter{
		OwnerUsername: "alice", Status: domain.JobStatusCompleted,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(filtered) != 1 || filtered[0].ID != "job-2" {
		t.Fatalf("status filter returned jobs=%v total=%d", jobIDs(filtered), total)
	}

	if err := s.DeleteJob(ctx, "job-2", "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner DeleteJob error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetJob(ctx, "job-2"); err != nil {
		t.Fatalf("cross-owner delete removed job: %v", err)
	}
	if err := s.DeleteJob(ctx, "job-2", " ALICE "); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteJob(ctx, "job-2", "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteJob missing error = %v, want ErrNotFound", err)
	}
}

func TestCreateJobDefaultsTimestampsToUTC(t *testing.T) {
	s := testStore(t)
	before := time.Now().UTC()
	job := &domain.Job{ID: "default-time", OwnerUsername: "User", Status: domain.JobStatusQueued}
	if err := s.CreateJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	after := time.Now().UTC()
	if job.CreatedAt.Before(before) || job.CreatedAt.After(after) ||
		job.UpdatedAt.Before(before) || job.UpdatedAt.After(after) ||
		job.CreatedAt.Location() != time.UTC || job.UpdatedAt.Location() != time.UTC {
		t.Fatalf("default timestamps not set to current UTC: created=%v updated=%v", job.CreatedAt, job.UpdatedAt)
	}
}

func TestJobStatusProgressAndResultUpdates(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	createTestJob(t, s, "job", "owner", domain.JobStatusQueued, time.Now().UTC())

	if err := s.UpdateJobStatus(ctx, "job", domain.JobStatusRunning, ""); err != nil {
		t.Fatal(err)
	}
	job, err := s.GetJob(ctx, "job")
	if err != nil {
		t.Fatal(err)
	}
	if job.StartedAt == nil || job.CompletedAt != nil {
		t.Fatalf("running timestamps: started=%v completed=%v", job.StartedAt, job.CompletedAt)
	}
	startedAt := *job.StartedAt
	if err := s.UpdateJobStatus(ctx, "job", domain.JobStatusCompleted, "done"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateJobProgress(ctx, "job", 8, 5, 1, 2, 4); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateJobResultPath(ctx, "job", "/tmp/result.xlsx"); err != nil {
		t.Fatal(err)
	}
	job, err = s.GetJob(ctx, "job")
	if err != nil {
		t.Fatal(err)
	}
	if job.StartedAt == nil || !job.StartedAt.Equal(startedAt) || job.CompletedAt == nil ||
		job.ErrorMessage != "done" || job.ProcessedCount != 8 || job.SuccessCount != 5 ||
		job.FailedCount != 1 || job.NoDataCount != 2 || job.CacheHitCount != 4 ||
		job.ResultXlsxPath != "/tmp/result.xlsx" {
		t.Fatalf("updated job fields mismatch: %+v", job)
	}
	if err := s.UpdateJobStatus(ctx, "missing", domain.JobStatusRunning, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateJobStatus missing error = %v", err)
	}
	if err := s.UpdateJobForceFresh(ctx, "job", true); err != nil {
		t.Fatal(err)
	}
	job, err = s.GetJob(ctx, "job")
	if err != nil {
		t.Fatal(err)
	}
	if !job.ForceFresh {
		t.Fatalf("expected ForceFresh=true after update")
	}
	if err := s.UpdateJobForceFresh(ctx, "job", false); err != nil {
		t.Fatal(err)
	}
	job, err = s.GetJob(ctx, "job")
	if err != nil {
		t.Fatal(err)
	}
	if job.ForceFresh {
		t.Fatalf("expected ForceFresh=false after update")
	}
	if err := s.UpdateJobForceFresh(ctx, "missing", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateJobForceFresh missing error = %v, want ErrNotFound", err)
	}
}

func TestMarkInterruptedJobsAndQueuedFIFO(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	base := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	for i, status := range []domain.JobStatus{
		domain.JobStatusRunning, domain.JobStatusPaused, domain.JobStatusQueued,
		domain.JobStatusCompleted, domain.JobStatusFailed, domain.JobStatusCancelled,
	} {
		createTestJob(t, s, string(rune('a'+i)), "fifo", status, base.Add(time.Duration(i)*time.Minute))
	}
	count, err := s.MarkInterruptedJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("MarkInterruptedJobs count = %d, want 3", count)
	}
	for _, id := range []string{"a", "b", "c"} {
		job, err := s.GetJob(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status != domain.JobStatusInterrupted {
			t.Errorf("job %s status = %s, want interrupted", id, job.Status)
		}
	}
	for _, id := range []string{"d", "e", "f"} {
		job, err := s.GetJob(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status == domain.JobStatusInterrupted {
			t.Errorf("terminal job %s was interrupted", id)
		}
	}
	for _, test := range []struct {
		id string
		at time.Time
	}{
		{"queued-later", base.Add(20 * time.Minute)},
		{"queued-first", base.Add(10 * time.Minute)},
	} {
		createTestJob(t, s, test.id, " FIFO ", domain.JobStatusQueued, test.at)
	}
	next, err := s.GetNextQueuedJobForOwner(ctx, "fifo")
	if err != nil {
		t.Fatal(err)
	}
	if next.ID != "queued-first" {
		t.Fatalf("next queued job = %q, want queued-first", next.ID)
	}
	if _, err := s.GetNextQueuedJobForOwner(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty queue error = %v, want ErrNotFound", err)
	}
}

func TestJobItemsBatchReadUpdateAndReset(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	createTestJob(t, s, "items-job", "owner", domain.JobStatusQueued, time.Now().UTC())
	items := []domain.JobItem{
		{JobID: "items-job", RowIndex: 2, MB: "2", Status: domain.JobItemStatusFailed, ErrorMessage: "temporary"},
		{JobID: "items-job", RowIndex: 0, MB: "0", Status: domain.JobItemStatusPending},
		{JobID: "items-job", RowIndex: 1, MB: "1", Status: domain.JobItemStatusSuccess},
		{JobID: "items-job", RowIndex: 3, MB: "3", Status: domain.JobItemStatusNoData},
	}
	if err := s.CreateJobItems(ctx, items); err != nil {
		t.Fatal(err)
	}
	for i, item := range items {
		if item.ID == 0 {
			t.Errorf("item %d ID was not populated", i)
		}
	}
	all, err := s.GetJobItems(ctx, "items-job")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 || all[0].RowIndex != 0 || all[3].RowIndex != 3 {
		t.Fatalf("GetJobItems not row ordered: %+v", all)
	}
	if all[0].OriginalRow == nil || all[0].Warnings == nil {
		t.Fatalf("nil item JSON fields not normalized: %+v", all[0])
	}
	pending, err := s.GetPendingJobItems(ctx, "items-job")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].RowIndex != 0 {
		t.Fatalf("pending items = %+v, want row 0 only", pending)
	}

	processedAt := time.Now().UTC().Truncate(time.Microsecond)
	failed := all[2]
	failed.Status = domain.JobItemStatusFailed
	failed.CompanyURL = "https://example.test/company"
	failed.InternalID = "internal"
	failed.ResolvedName = "Resolved"
	failed.FinancialsJSON = `{"sales":1}`
	failed.OwnershipJSON = `{"owners":[]}`
	failed.NetworkJSON = `{"directors":[]}`
	failed.ErrorMessage = "request failed"
	failed.Warnings = []string{"warning"}
	failed.FromCache = true
	failed.DurationMS = 123
	failed.ProcessedAt = &processedAt
	if err := s.UpdateJobItemResult(ctx, &failed); err != nil {
		t.Fatal(err)
	}
	updated, err := s.GetJobItems(ctx, "items-job")
	if err != nil {
		t.Fatal(err)
	}
	result := updated[2]
	if result.Status != domain.JobItemStatusFailed || result.CompanyURL != failed.CompanyURL ||
		result.InternalID != failed.InternalID || result.ResolvedName != failed.ResolvedName ||
		result.FinancialsJSON != failed.FinancialsJSON || result.OwnershipJSON != failed.OwnershipJSON ||
		result.NetworkJSON != failed.NetworkJSON || result.ErrorMessage != failed.ErrorMessage ||
		!reflect.DeepEqual(result.Warnings, failed.Warnings) || !result.FromCache ||
		result.DurationMS != 123 || result.ProcessedAt == nil || !result.ProcessedAt.Equal(processedAt) {
		t.Fatalf("updated item result mismatch: %+v", result)
	}
	reset, err := s.ResetFailedJobItems(ctx, "items-job")
	if err != nil {
		t.Fatal(err)
	}
	if reset != 1 {
		t.Fatalf("ResetFailedJobItems count = %d, want 1", reset)
	}
	afterReset, err := s.GetJobItems(ctx, "items-job")
	if err != nil {
		t.Fatal(err)
	}
	statuses := map[int]domain.JobItemStatus{}
	for _, item := range afterReset {
		statuses[item.RowIndex] = item.Status
		if item.RowIndex == 2 && (item.ErrorMessage != "" || item.ProcessedAt != nil) {
			t.Fatalf("failed item reset did not clear details: %+v", item)
		}
	}
	if statuses[0] != domain.JobItemStatusPending || statuses[1] != domain.JobItemStatusSuccess ||
		statuses[2] != domain.JobItemStatusPending || statuses[3] != domain.JobItemStatusNoData {
		t.Fatalf("item statuses after reset: %v", statuses)
	}
}

func jobIDs(jobs []domain.Job) []string {
	ids := make([]string, len(jobs))
	for i := range jobs {
		ids[i] = jobs[i].ID
	}
	return ids
}
