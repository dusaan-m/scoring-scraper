package worker

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/email"
	"github.com/dusaan-m/scoring-scraper/internal/scraper"
	"github.com/xuri/excelize/v2"
)

type recordedNotification struct {
	jobID  string
	status email.NotificationStatus
	job    domain.Job
}

type recordingNotifier struct {
	mu    sync.Mutex
	items []recordedNotification
}

func (n *recordingNotifier) SendJobNotification(_ context.Context, job domain.Job, status email.NotificationStatus) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.items = append(n.items, recordedNotification{jobID: job.ID, status: status, job: job})
	return nil
}

func (n *recordingNotifier) all() []recordedNotification {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]recordedNotification(nil), n.items...)
}

func sampleSuccessResult(query string) *scraper.ScrapeResult {
	val := 1000.0
	return &scraper.ScrapeResult{
		Search: scraper.SearchResult{
			CompanyURL:   "http://www.scoring.rs/Firma/CO_" + query,
			InternalID:   query,
			ResolvedName: "Company " + query,
			MB:           query,
		},
		Currency: domain.CurrencyEUR,
		Skraceni: domain.FinancialTable{
			"Poslovni prihodi": {2024: {Raw: "1.000,00", Numeric: &val}},
		},
	}
}

func waitForJobStatusEvent(t *testing.T, ch <-chan Event, want domain.JobStatus) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("event channel closed waiting for status %s", want)
			}
			if ev.Status == want && (ev.Type == EventTypeStatus || ev.Type == EventTypeProgress) {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for job status event %s", want)
		}
	}
}

func waitForItemDoneEvent(t *testing.T, ch <-chan Event, mb string) {
	t.Helper()
	waitForItemDoneSet(t, ch, mb)
}

func waitForItemDoneSet(t *testing.T, ch <-chan Event, mbs ...string) {
	t.Helper()
	remaining := make(map[string]bool, len(mbs))
	for _, mb := range mbs {
		remaining[mb] = true
	}
	deadline := time.After(5 * time.Second)
	for len(remaining) > 0 {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("event channel closed waiting for item_done %v", remaining)
			}
			if ev.Type == EventTypeItemDone && ev.Item != nil {
				delete(remaining, ev.Item.MB)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for item_done %v", remaining)
		}
	}
}

func TestManagerPerUserFIFOQueueAndMultiUserParallelism(t *testing.T) {
	s := openTestStore(t)
	notifier := &recordingNotifier{}

	job1Started := make(chan struct{})
	job1Release := make(chan struct{})
	var job1StartOnce sync.Once

	var mu sync.Mutex
	var order []string

	client := &stubScraperClient{
		scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
			if req.Query == "A1" {
				job1StartOnce.Do(func() { close(job1Started) })
				select {
				case <-job1Release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			mu.Lock()
			order = append(order, req.Query)
			mu.Unlock()
			return sampleSuccessResult(req.Query), nil
		},
	}

	mgr, err := NewManager(ManagerConfig{
		Store:            s,
		Notifier:         notifier,
		ClientFactory:    func(u, p string) (ScraperClient, error) { return client, nil },
		DataDir:          t.TempDir(),
		WorkersPerJob:    1,
		MaxGlobalWorkers: 4,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	emailCfg := domain.EmailSettings{
		Enabled:    true,
		OnSuccess:  true,
		OnCancel:   true,
		Recipients: []string{"user@example.com"},
	}

	jobA1, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies:     []domain.CompanyInput{{RowIndex: 1, MB: "A1"}},
		Config:        domain.JobConfig{Currency: domain.CurrencyEUR, SelectedYears: []int{2024}, EmailSettings: emailCfg},
	})
	if err != nil {
		t.Fatalf("SubmitJob A1: %v", err)
	}
	<-job1Started

	jobA2, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies:     []domain.CompanyInput{{RowIndex: 1, MB: "A2"}},
		Config:        domain.JobConfig{Currency: domain.CurrencyEUR, SelectedYears: []int{2024}, EmailSettings: emailCfg},
	})
	if err != nil {
		t.Fatalf("SubmitJob A2: %v", err)
	}
	jobA3, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies:     []domain.CompanyInput{{RowIndex: 1, MB: "A3"}},
		Config:        domain.JobConfig{Currency: domain.CurrencyEUR, SelectedYears: []int{2024}, EmailSettings: emailCfg},
	})
	if err != nil {
		t.Fatalf("SubmitJob A3: %v", err)
	}

	// Both A2 and A3 must remain queued while A1 is running.
	if j2, _ := s.GetJob(context.Background(), jobA2.ID); j2.Status != domain.JobStatusQueued {
		t.Fatalf("A2 status = %s, want queued", j2.Status)
	}
	if j3, _ := s.GetJob(context.Background(), jobA3.ID); j3.Status != domain.JobStatusQueued {
		t.Fatalf("A3 status = %s, want queued", j3.Status)
	}

	// Cancel queued job A2.
	if err := mgr.CancelJob(context.Background(), jobA2.ID, "alice"); err != nil {
		t.Fatalf("CancelJob A2: %v", err)
	}
	if mgr.HasCredentials(jobA2.ID) {
		t.Fatalf("queued cancelled job A2 retained credentials")
	}
	if j2, _ := s.GetJob(context.Background(), jobA2.ID); j2.Status != domain.JobStatusCancelled {
		t.Fatalf("A2 status after cancel = %s, want cancelled", j2.Status)
	}

	// User B submits job B1 while Alice's A1 is still blocked -> B1 must complete concurrently!
	jobB1, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "bob",
		Credentials:   Credentials{Username: "bob", Password: "pw"},
		Companies:     []domain.CompanyInput{{RowIndex: 1, MB: "B1"}},
		Config:        domain.JobConfig{Currency: domain.CurrencyEUR, SelectedYears: []int{2024}},
	})
	if err != nil {
		t.Fatalf("SubmitJob B1: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := mgr.WaitJob(waitCtx, jobB1.ID); err != nil {
		t.Fatalf("WaitJob B1 while A1 blocked: %v", err)
	}

	// Release A1 -> A1 finishes, then A3 runs automatically.
	close(job1Release)
	if err := mgr.WaitJob(waitCtx, jobA1.ID); err != nil {
		t.Fatalf("WaitJob A1: %v", err)
	}
	if err := mgr.WaitJob(waitCtx, jobA3.ID); err != nil {
		t.Fatalf("WaitJob A3: %v", err)
	}

	mu.Lock()
	gotOrder := append([]string(nil), order...)
	mu.Unlock()
	// B1 finished before A1 released, A1 finished before A3, A2 never ran.
	if len(gotOrder) != 3 || gotOrder[0] != "B1" || gotOrder[1] != "A1" || gotOrder[2] != "A3" {
		t.Fatalf("execution order = %v, want [B1 A1 A3]", gotOrder)
	}

	var sawCancelEmail bool
	for _, n := range notifier.all() {
		if n.jobID == jobA2.ID && n.status == email.StatusCancelled {
			sawCancelEmail = true
		}
	}
	if !sawCancelEmail {
		t.Fatalf("expected cancellation notification email for queued job A2")
	}
}

func TestManagerBoundedGlobalWorkersAndPauseReleasesSlots(t *testing.T) {
	s := openTestStore(t)

	var current atomic.Int32
	var maxSeen atomic.Int32
	aTwoActive := make(chan struct{})
	aRelease := make(chan struct{})
	var aCount atomic.Int32

	client := &stubScraperClient{
		scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
			cur := current.Add(1)
			for {
				prev := maxSeen.Load()
				if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer current.Add(-1)

			if strings.HasPrefix(req.Query, "A") {
				if aCount.Add(1) == 2 {
					close(aTwoActive)
				}
				select {
				case <-aRelease:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return sampleSuccessResult(req.Query), nil
		},
	}

	mgr, err := NewManager(ManagerConfig{
		Store:            s,
		ClientFactory:    func(u, p string) (ScraperClient, error) { return client, nil },
		DataDir:          t.TempDir(),
		WorkersPerJob:    3,
		MaxGlobalWorkers: 2,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Job A has 4 items, WorkersPerJob=3, MaxGlobalWorkers=2 -> at most 2 workers enter ScrapeCompany.
	jobA, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies: []domain.CompanyInput{
			{RowIndex: 1, MB: "A1"},
			{RowIndex: 2, MB: "A2"},
			{RowIndex: 3, MB: "A3"},
			{RowIndex: 4, MB: "A4"},
		},
		Config: domain.JobConfig{Currency: domain.CurrencyEUR, SelectedYears: []int{2024}},
	})
	if err != nil {
		t.Fatalf("SubmitJob A: %v", err)
	}
	<-aTwoActive

	subA, unsubA := mgr.Hub().Subscribe(jobA.ID)
	defer unsubA()

	// Pause Job A while its 2 items hold the 2 global slots, then release those 2 items.
	if err := mgr.PauseJob(context.Background(), jobA.ID, "alice"); err != nil {
		t.Fatalf("PauseJob A: %v", err)
	}
	waitForJobStatusEvent(t, subA, domain.JobStatusPaused)
	close(aRelease)
	// Wait until both in-flight A1/A2 checkpoint and release globalSem.
	waitForItemDoneSet(t, subA, "A1", "A2")

	// Now Job A is paused with A3 & A4 remaining; Bob's Job B (2 workers) must run and complete!
	jobB, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "bob",
		Credentials:   Credentials{Username: "bob", Password: "pw"},
		Companies: []domain.CompanyInput{
			{RowIndex: 1, MB: "B1"},
			{RowIndex: 2, MB: "B2"},
		},
		Config: domain.JobConfig{Currency: domain.CurrencyEUR, SelectedYears: []int{2024}},
	})
	if err != nil {
		t.Fatalf("SubmitJob B: %v", err)
	}

	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := mgr.WaitJob(waitCtx, jobB.ID); err != nil {
		t.Fatalf("Job B blocked while Job A was paused: %v", err)
	}

	// Resume Job A alongside a concurrent Job C so both compete for MaxGlobalWorkers=2.
	if err := mgr.ResumeJob(context.Background(), jobA.ID, "alice", Credentials{}); err != nil {
		t.Fatalf("ResumeJob A: %v", err)
	}
	jobC, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "carol",
		Credentials:   Credentials{Username: "carol", Password: "pw"},
		Companies: []domain.CompanyInput{
			{RowIndex: 1, MB: "C1"},
			{RowIndex: 2, MB: "C2"},
		},
		Config: domain.JobConfig{Currency: domain.CurrencyEUR, SelectedYears: []int{2024}},
	})
	if err != nil {
		t.Fatalf("SubmitJob C: %v", err)
	}
	if err := mgr.WaitJob(waitCtx, jobA.ID); err != nil {
		t.Fatalf("WaitJob A: %v", err)
	}
	if err := mgr.WaitJob(waitCtx, jobC.ID); err != nil {
		t.Fatalf("WaitJob C: %v", err)
	}

	if maxSeen.Load() > 2 {
		t.Fatalf("global concurrent workers exceeded limit 2: maxSeen=%d", maxSeen.Load())
	}
}

func TestManagerPauseResumeAndComplete(t *testing.T) {
	s := openTestStore(t)
	started100 := make(chan struct{})
	release100 := make(chan struct{})

	var mu sync.Mutex
	var scraped []string

	client := &stubScraperClient{
		scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
			if req.Query == "100" {
				close(started100)
				<-release100
			}
			mu.Lock()
			scraped = append(scraped, req.Query)
			mu.Unlock()
			return sampleSuccessResult(req.Query), nil
		},
	}

	mgr, err := NewManager(ManagerConfig{
		Store:            s,
		ClientFactory:    func(u, p string) (ScraperClient, error) { return client, nil },
		DataDir:          t.TempDir(),
		WorkersPerJob:    1,
		MaxGlobalWorkers: 2,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	job, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies: []domain.CompanyInput{
			{RowIndex: 1, MB: "100"},
			{RowIndex: 2, MB: "200"},
			{RowIndex: 3, MB: "300"},
		},
		Config: domain.JobConfig{Currency: domain.CurrencyEUR, SelectedYears: []int{2024}},
	})
	if err != nil {
		t.Fatalf("SubmitJob: %v", err)
	}

	sub, unsub := mgr.Hub().Subscribe(job.ID)
	defer unsub()

	<-started100
	if err := mgr.PauseJob(context.Background(), job.ID, "alice"); err != nil {
		t.Fatalf("PauseJob: %v", err)
	}
	waitForJobStatusEvent(t, sub, domain.JobStatusPaused)
	close(release100)
	waitForItemDoneEvent(t, sub, "100")

	// Verify DB is paused and 200/300 have not started.
	pausedJob, _ := s.GetJob(context.Background(), job.ID)
	if pausedJob.Status != domain.JobStatusPaused {
		t.Fatalf("pausedJob.Status = %s, want paused", pausedJob.Status)
	}
	mu.Lock()
	scrapedDuringPause := append([]string(nil), scraped...)
	mu.Unlock()
	if len(scrapedDuringPause) != 1 || scrapedDuringPause[0] != "100" {
		t.Fatalf("scraped during pause = %v, want [100]", scrapedDuringPause)
	}
	itemsDuringPause, _ := s.GetJobItems(context.Background(), job.ID)
	if itemsDuringPause[0].Status != domain.JobItemStatusSuccess ||
		itemsDuringPause[1].Status != domain.JobItemStatusPending ||
		itemsDuringPause[2].Status != domain.JobItemStatusPending {
		t.Fatalf("unexpected item statuses while paused: %+v", itemsDuringPause)
	}

	if err := mgr.ResumeJob(context.Background(), job.ID, "alice", Credentials{}); err != nil {
		t.Fatalf("ResumeJob: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := mgr.WaitJob(waitCtx, job.ID); err != nil {
		t.Fatalf("WaitJob after resume: %v", err)
	}

	finalJob, _ := s.GetJob(context.Background(), job.ID)
	if finalJob.Status != domain.JobStatusCompleted || finalJob.SuccessCount != 3 || finalJob.ResultXlsxPath == "" {
		t.Fatalf("unexpected final job after resume: %+v", finalJob)
	}
	if _, err := os.Stat(finalJob.ResultXlsxPath); err != nil {
		t.Fatalf("missing exported workbook: %v", err)
	}
}

func TestManagerCancelWhileRunningAndWhilePaused(t *testing.T) {
	t.Run("cancel while running", func(t *testing.T) {
		s := openTestStore(t)
		notifier := &recordingNotifier{}
		started200 := make(chan struct{})

		client := &stubScraperClient{
			scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
				if req.Query == "200" {
					close(started200)
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return sampleSuccessResult(req.Query), nil
			},
		}

		mgr, err := NewManager(ManagerConfig{
			Store:            s,
			Notifier:         notifier,
			ClientFactory:    func(u, p string) (ScraperClient, error) { return client, nil },
			DataDir:          t.TempDir(),
			WorkersPerJob:    1,
			MaxGlobalWorkers: 2,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}

		job, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
			OwnerUsername: "alice",
			Credentials:   Credentials{Username: "alice", Password: "pw"},
			Companies: []domain.CompanyInput{
				{RowIndex: 1, MB: "100"},
				{RowIndex: 2, MB: "200"},
				{RowIndex: 3, MB: "300"},
			},
			Config: domain.JobConfig{
				Currency:      domain.CurrencyEUR,
				SelectedYears: []int{2024},
				EmailSettings: domain.EmailSettings{Enabled: true, OnCancel: true, Recipients: []string{"a@example.com"}},
			},
		})
		if err != nil {
			t.Fatalf("SubmitJob: %v", err)
		}

		<-started200
		if err := mgr.CancelJob(context.Background(), job.ID, "alice"); err != nil {
			t.Fatalf("CancelJob: %v", err)
		}
		waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := mgr.WaitJob(waitCtx, job.ID); err != nil {
			t.Fatalf("WaitJob: %v", err)
		}

		if mgr.HasCredentials(job.ID) {
			t.Fatalf("credentials retained after cancel")
		}
		got, _ := s.GetJob(context.Background(), job.ID)
		if got.Status != domain.JobStatusCancelled || !strings.HasSuffix(got.ResultXlsxPath, "_partial.xlsx") {
			t.Fatalf("unexpected cancelled job: %+v", got)
		}
		if _, err := os.Stat(got.ResultXlsxPath); err != nil {
			t.Fatalf("missing partial xlsx: %v", err)
		}
		wb, err := excelize.OpenFile(got.ResultXlsxPath)
		if err != nil {
			t.Fatalf("open partial xlsx: %v", err)
		}
		_ = wb.Close()

		items, _ := s.GetJobItems(context.Background(), job.ID)
		if items[0].Status != domain.JobItemStatusSuccess ||
			items[1].Status != domain.JobItemStatusPending ||
			items[2].Status != domain.JobItemStatusPending {
			t.Fatalf("interrupted items must stay pending (not failed): %+v", items)
		}
		if len(notifier.all()) != 1 || notifier.all()[0].status != email.StatusCancelled {
			t.Fatalf("expected cancellation email, got %+v", notifier.all())
		}
	})

	t.Run("cancel while paused", func(t *testing.T) {
		s := openTestStore(t)
		notifier := &recordingNotifier{}
		started100 := make(chan struct{})
		release100 := make(chan struct{})

		client := &stubScraperClient{
			scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
				if req.Query == "100" {
					close(started100)
					<-release100
				}
				return sampleSuccessResult(req.Query), nil
			},
		}

		mgr, err := NewManager(ManagerConfig{
			Store:            s,
			Notifier:         notifier,
			ClientFactory:    func(u, p string) (ScraperClient, error) { return client, nil },
			DataDir:          t.TempDir(),
			WorkersPerJob:    1,
			MaxGlobalWorkers: 2,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}

		job, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
			OwnerUsername: "alice",
			Credentials:   Credentials{Username: "alice", Password: "pw"},
			Companies: []domain.CompanyInput{
				{RowIndex: 1, MB: "100"},
				{RowIndex: 2, MB: "200"},
			},
			Config: domain.JobConfig{
				Currency:      domain.CurrencyEUR,
				SelectedYears: []int{2024},
				EmailSettings: domain.EmailSettings{Enabled: true, OnCancel: true, Recipients: []string{"a@example.com"}},
			},
		})
		if err != nil {
			t.Fatalf("SubmitJob: %v", err)
		}
		sub, unsub := mgr.Hub().Subscribe(job.ID)
		defer unsub()

		<-started100
		if err := mgr.PauseJob(context.Background(), job.ID, "alice"); err != nil {
			t.Fatalf("PauseJob: %v", err)
		}
		waitForJobStatusEvent(t, sub, domain.JobStatusPaused)
		close(release100)
		waitForItemDoneEvent(t, sub, "100")

		if err := mgr.CancelJob(context.Background(), job.ID, "alice"); err != nil {
			t.Fatalf("CancelJob while paused: %v", err)
		}
		waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := mgr.WaitJob(waitCtx, job.ID); err != nil {
			t.Fatalf("WaitJob: %v", err)
		}

		got, _ := s.GetJob(context.Background(), job.ID)
		if got.Status != domain.JobStatusCancelled || !strings.HasSuffix(got.ResultXlsxPath, "_partial.xlsx") {
			t.Fatalf("unexpected job cancelled while paused: %+v", got)
		}
		if mgr.HasCredentials(job.ID) {
			t.Fatalf("credentials retained after paused cancel")
		}
		if len(notifier.all()) != 1 || notifier.all()[0].status != email.StatusCancelled {
			t.Fatalf("expected cancellation email, got %+v", notifier.all())
		}
	})
}

func TestManagerCrashRecoveryAndCheckpointResume(t *testing.T) {
	s := openTestStore(t)
	dataDir := t.TempDir()
	notifier := &recordingNotifier{}

	started200 := make(chan struct{})
	client1 := &stubScraperClient{
		scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
			if req.Query == "200" {
				close(started200)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return sampleSuccessResult(req.Query), nil
		},
	}

	mgr1, err := NewManager(ManagerConfig{
		Store:            s,
		Notifier:         notifier,
		ClientFactory:    func(u, p string) (ScraperClient, error) { return client1, nil },
		DataDir:          dataDir,
		WorkersPerJob:    1,
		MaxGlobalWorkers: 2,
	})
	if err != nil {
		t.Fatalf("NewManager 1: %v", err)
	}

	emailCfg := domain.EmailSettings{
		Enabled:    true,
		OnSuccess:  true,
		OnFailure:  true,
		OnCancel:   true,
		Recipients: []string{"a@example.com"},
	}

	job1, err := mgr1.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies: []domain.CompanyInput{
			{RowIndex: 1, MB: "100"},
			{RowIndex: 2, MB: "200"},
			{RowIndex: 3, MB: "300"},
		},
		Config: domain.JobConfig{Currency: domain.CurrencyEUR, SelectedYears: []int{2024}, EmailSettings: emailCfg},
	})
	if err != nil {
		t.Fatalf("SubmitJob 1: %v", err)
	}
	job2, err := mgr1.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies:     []domain.CompanyInput{{RowIndex: 1, MB: "400"}},
		Config:        domain.JobConfig{Currency: domain.CurrencyEUR, SelectedYears: []int{2024}, EmailSettings: emailCfg},
	})
	if err != nil {
		t.Fatalf("SubmitJob 2: %v", err)
	}

	<-started200
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	if err := mgr1.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	if mgr1.HasCredentials(job1.ID) || mgr1.HasCredentials(job2.ID) {
		t.Fatalf("credentials retained after shutdown")
	}
	if len(notifier.all()) != 0 {
		t.Fatalf("shutdown interruption must not send cancel/fail email, got %+v", notifier.all())
	}

	j1, _ := s.GetJob(context.Background(), job1.ID)
	j2, _ := s.GetJob(context.Background(), job2.ID)
	if j1.Status != domain.JobStatusInterrupted || j2.Status != domain.JobStatusInterrupted {
		t.Fatalf("statuses after shutdown = (%s, %s), want interrupted", j1.Status, j2.Status)
	}
	j1Items, _ := s.GetJobItems(context.Background(), job1.ID)
	if j1Items[0].Status != domain.JobItemStatusSuccess ||
		j1Items[1].Status != domain.JobItemStatusPending ||
		j1Items[2].Status != domain.JobItemStatusPending {
		t.Fatalf("unexpected items after shutdown: %+v", j1Items)
	}

	// Simulate an ungraceful crash leaving a running job in SQLite.
	crashedJob := &domain.Job{
		ID:            "crashed-running",
		OwnerUsername: "alice",
		Status:        domain.JobStatusRunning,
		Currency:      domain.CurrencyEUR,
		SelectedYears: []int{2024},
		TotalRows:     2,
		ProcessedCount: 1,
		SuccessCount:  1,
		EmailSettings: emailCfg,
	}
	if err := s.CreateJob(context.Background(), crashedJob); err != nil {
		t.Fatalf("CreateJob crashed: %v", err)
	}
	if err := s.CreateJobItems(context.Background(), []domain.JobItem{
		{JobID: crashedJob.ID, RowIndex: 1, MB: "901", Status: domain.JobItemStatusSuccess},
		{JobID: crashedJob.ID, RowIndex: 2, MB: "902", Status: domain.JobItemStatusPending},
	}); err != nil {
		t.Fatalf("CreateJobItems crashed: %v", err)
	}

	var mu sync.Mutex
	var resumedQueries []string
	client2 := &stubScraperClient{
		scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
			mu.Lock()
			resumedQueries = append(resumedQueries, req.Query)
			mu.Unlock()
			return sampleSuccessResult(req.Query), nil
		},
	}

	mgr2, err := NewManager(ManagerConfig{
		Store:            s,
		Notifier:         notifier,
		ClientFactory:    func(u, p string) (ScraperClient, error) { return client2, nil },
		DataDir:          dataDir,
		WorkersPerJob:    2,
		MaxGlobalWorkers: 4,
	})
	if err != nil {
		t.Fatalf("NewManager 2: %v", err)
	}
	recovered, err := mgr2.RecoverInterrupted(context.Background())
	if err != nil || recovered != 1 {
		t.Fatalf("RecoverInterrupted = (%d, %v), want (1, nil)", recovered, err)
	}

	// Resume job1 from checkpoint -> must scrape ONLY 200 and 300 (never re-scrape 100!).
	if err := mgr2.ResumeJob(context.Background(), job1.ID, "alice", Credentials{Username: "alice", Password: "pw"}); err != nil {
		t.Fatalf("ResumeJob after crash: %v", err)
	}
	waitCtx, cancelWait := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelWait()
	if err := mgr2.WaitJob(waitCtx, job1.ID); err != nil {
		t.Fatalf("WaitJob 1 on mgr2: %v", err)
	}

	mu.Lock()
	gotResumed := append([]string(nil), resumedQueries...)
	mu.Unlock()
	if len(gotResumed) != 2 || gotResumed[0] == "100" || gotResumed[1] == "100" {
		t.Fatalf("resumed scrapes = %v, expected only [200, 300] without re-scraping 100", gotResumed)
	}
	j1Done, _ := s.GetJob(context.Background(), job1.ID)
	if j1Done.Status != domain.JobStatusCompleted || j1Done.SuccessCount != 3 || !strings.HasSuffix(j1Done.ResultXlsxPath, job1.ID+".xlsx") {
		t.Fatalf("unexpected resumed job1 completion: %+v", j1Done)
	}
	if _, err := os.Stat(j1Done.ResultXlsxPath); err != nil {
		t.Fatalf("missing resumed full workbook: %v", err)
	}

	// Cancel interrupted job with partial progress exports partial xlsx.
	if err := mgr2.CancelJob(context.Background(), crashedJob.ID, "alice"); err != nil {
		t.Fatalf("CancelJob interrupted: %v", err)
	}
	crashedCancelled, _ := s.GetJob(context.Background(), crashedJob.ID)
	if crashedCancelled.Status != domain.JobStatusCancelled || !strings.HasSuffix(crashedCancelled.ResultXlsxPath, "_partial.xlsx") {
		t.Fatalf("unexpected cancelled interrupted job: %+v", crashedCancelled)
	}
	if _, err := os.Stat(crashedCancelled.ResultXlsxPath); err != nil {
		t.Fatalf("missing interrupted-cancelled partial workbook: %v", err)
	}
}

func TestManagerRetryFailedOnly(t *testing.T) {
	s := openTestStore(t)
	notifier := &recordingNotifier{}

	var failBad atomic.Bool
	failBad.Store(true)

	var mu sync.Mutex
	var scrapeCalls []string

	client := &stubScraperClient{
		scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
			mu.Lock()
			scrapeCalls = append(scrapeCalls, req.Query)
			mu.Unlock()
			if req.Query == "bad" && failBad.Load() {
				return nil, errors.New("temporary 503 error")
			}
			return sampleSuccessResult(req.Query), nil
		},
	}

	mgr, err := NewManager(ManagerConfig{
		Store:            s,
		Notifier:         notifier,
		ClientFactory:    func(u, p string) (ScraperClient, error) { return client, nil },
		DataDir:          t.TempDir(),
		WorkersPerJob:    2,
		MaxGlobalWorkers: 4,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	job, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies: []domain.CompanyInput{
			{RowIndex: 1, MB: "100"},
			{RowIndex: 2, MB: "200"},
			{RowIndex: 3, MB: "bad"},
		},
		Config: domain.JobConfig{
			Currency:           domain.CurrencyEUR,
			SelectedYears:      []int{2024},
			SelectedCategories: []string{"Poslovni prihodi"},
			EmailSettings: domain.EmailSettings{
				Enabled:    true,
				OnSuccess:  true,
				Recipients: []string{"a@example.com"},
			},
		},
	})
	if err != nil {
		t.Fatalf("SubmitJob: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := mgr.WaitJob(waitCtx, job.ID); err != nil {
		t.Fatalf("WaitJob initial: %v", err)
	}

	initialJob, _ := s.GetJob(context.Background(), job.ID)
	if initialJob.Status != domain.JobStatusCompleted || initialJob.SuccessCount != 2 || initialJob.FailedCount != 1 {
		t.Fatalf("unexpected initial counts: %+v", initialJob)
	}

	// Seed cache for "bad" to confirm RetryFailed forces ForceFresh=true and bypasses cache!
	now := time.Now().UTC()
	if err := s.UpsertCachedCompany(context.Background(), &domain.CachedCompany{
		MB:                  "bad",
		Currency:            domain.CurrencyEUR,
		SkraceniJSON:        "{}",
		FinancialsFetchedAt: &now,
		UpdatedAt:           now,
	}); err != nil {
		t.Fatalf("seed cache: %v", err)
	}

	mu.Lock()
	scrapeCalls = nil
	mu.Unlock()
	failBad.Store(false)

	if err := mgr.RetryFailed(context.Background(), job.ID, "alice", Credentials{Username: "alice", Password: "pw"}); err != nil {
		t.Fatalf("RetryFailed: %v", err)
	}
	if err := mgr.WaitJob(waitCtx, job.ID); err != nil {
		t.Fatalf("WaitJob retry: %v", err)
	}

	mu.Lock()
	retryCalls := append([]string(nil), scrapeCalls...)
	mu.Unlock()
	if len(retryCalls) != 1 || retryCalls[0] != "bad" {
		t.Fatalf("RetryFailed scraped = %v, want only [bad]", retryCalls)
	}

	retriedJob, _ := s.GetJob(context.Background(), job.ID)
	if !retriedJob.ForceFresh || retriedJob.Status != domain.JobStatusCompleted ||
		retriedJob.SuccessCount != 3 || retriedJob.FailedCount != 0 {
		t.Fatalf("unexpected retried job: %+v", retriedJob)
	}

	items, _ := s.GetJobItems(context.Background(), job.ID)
	if items[2].Status != domain.JobItemStatusSuccess || items[2].FromCache {
		t.Fatalf("retried item did not bypass cache or succeed: %+v", items[2])
	}

	// Subsequent RetryFailed with 0 failed items must return ErrNoFailedItems.
	if err := mgr.RetryFailed(context.Background(), job.ID, "alice", Credentials{Username: "alice", Password: "pw"}); !errors.Is(err, ErrNoFailedItems) {
		t.Fatalf("RetryFailed with 0 failed items = %v, want ErrNoFailedItems", err)
	}

	// Initial completion + retried completion = 2 success notifications.
	if len(notifier.all()) != 2 {
		t.Fatalf("notification count = %d, want 2", len(notifier.all()))
	}
}

func TestManagerFatalInvalidCredentials(t *testing.T) {
	t.Run("login failure fails immediately", func(t *testing.T) {
		s := openTestStore(t)
		notifier := &recordingNotifier{}
		var scrapeCount atomic.Int32

		client := &stubScraperClient{
			loginFn: func(ctx context.Context) error {
				return fmt.Errorf("%w: bad password", scraper.ErrInvalidCredentials)
			},
			scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
				scrapeCount.Add(1)
				return sampleSuccessResult(req.Query), nil
			},
		}

		mgr, err := NewManager(ManagerConfig{
			Store:            s,
			Notifier:         notifier,
			ClientFactory:    func(u, p string) (ScraperClient, error) { return client, nil },
			DataDir:          t.TempDir(),
			WorkersPerJob:    2,
			MaxGlobalWorkers: 4,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}

		job, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
			OwnerUsername: "alice",
			Credentials:   Credentials{Username: "alice", Password: "wrong"},
			Companies: []domain.CompanyInput{
				{RowIndex: 1, MB: "100"},
				{RowIndex: 2, MB: "200"},
			},
			Config: domain.JobConfig{
				Currency:      domain.CurrencyEUR,
				SelectedYears: []int{2024},
				EmailSettings: domain.EmailSettings{Enabled: true, OnFailure: true, Recipients: []string{"a@example.com"}},
			},
		})
		if err != nil {
			t.Fatalf("SubmitJob: %v", err)
		}
		waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := mgr.WaitJob(waitCtx, job.ID); err != nil {
			t.Fatalf("WaitJob: %v", err)
		}

		if scrapeCount.Load() != 0 {
			t.Fatalf("ScrapeCompany called %d times despite login failure", scrapeCount.Load())
		}
		if mgr.HasCredentials(job.ID) {
			t.Fatalf("credentials retained after fatal login failure")
		}
		got, _ := s.GetJob(context.Background(), job.ID)
		if got.Status != domain.JobStatusFailed || !strings.Contains(got.ErrorMessage, "invalid credentials") {
			t.Fatalf("unexpected failed job: %+v", got)
		}
		if len(notifier.all()) != 1 || notifier.all()[0].status != email.StatusFailure {
			t.Fatalf("expected failure notification, got %+v", notifier.all())
		}
	})

	t.Run("mid-job invalid credentials exports partial and stops remaining", func(t *testing.T) {
		s := openTestStore(t)
		notifier := &recordingNotifier{}
		var thirdAttempted atomic.Bool

		client := &stubScraperClient{
			scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
				switch req.Query {
				case "100":
					return sampleSuccessResult(req.Query), nil
				case "200":
					return nil, scraper.ErrInvalidCredentials
				default:
					thirdAttempted.Store(true)
					return sampleSuccessResult(req.Query), nil
				}
			},
		}

		mgr, err := NewManager(ManagerConfig{
			Store:            s,
			Notifier:         notifier,
			ClientFactory:    func(u, p string) (ScraperClient, error) { return client, nil },
			DataDir:          t.TempDir(),
			WorkersPerJob:    1,
			MaxGlobalWorkers: 2,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}

		job, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
			OwnerUsername: "alice",
			Credentials:   Credentials{Username: "alice", Password: "pw"},
			Companies: []domain.CompanyInput{
				{RowIndex: 1, MB: "100"},
				{RowIndex: 2, MB: "200"},
				{RowIndex: 3, MB: "300"},
			},
			Config: domain.JobConfig{
				Currency:      domain.CurrencyEUR,
				SelectedYears: []int{2024},
				EmailSettings: domain.EmailSettings{Enabled: true, OnFailure: true, Recipients: []string{"a@example.com"}},
			},
		})
		if err != nil {
			t.Fatalf("SubmitJob: %v", err)
		}
		waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := mgr.WaitJob(waitCtx, job.ID); err != nil {
			t.Fatalf("WaitJob: %v", err)
		}

		if thirdAttempted.Load() {
			t.Fatalf("300 should not have been attempted after ErrInvalidCredentials")
		}
		got, _ := s.GetJob(context.Background(), job.ID)
		if got.Status != domain.JobStatusFailed || !strings.HasSuffix(got.ResultXlsxPath, "_partial.xlsx") {
			t.Fatalf("unexpected mid-job fatal state: %+v", got)
		}
		if len(notifier.all()) != 1 || notifier.all()[0].status != email.StatusFailure {
			t.Fatalf("expected failure notification, got %+v", notifier.all())
		}
	})
}

func TestManagerCrossOwnerAuthAndZeroDiskCredentialAudit(t *testing.T) {
	const secretPassword = "top-secret-password-audit-999"
	s := openTestStore(t)

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	started := make(chan struct{})
	release := make(chan struct{})
	client := &stubScraperClient{
		scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
			if req.Query == "100" {
				close(started)
				<-release
			}
			return sampleSuccessResult(req.Query), nil
		},
	}

	mgr, err := NewManager(ManagerConfig{
		Store:            s,
		ClientFactory:    func(u, p string) (ScraperClient, error) { return client, nil },
		DataDir:          t.TempDir(),
		WorkersPerJob:    1,
		MaxGlobalWorkers: 2,
		Logger:           logger,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	creds := Credentials{Username: "alice", Password: secretPassword}
	logger.Info("submitting job with creds", "creds", creds)

	job, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   creds,
		Companies:     []domain.CompanyInput{{RowIndex: 1, MB: "100"}},
		Config:        domain.JobConfig{Currency: domain.CurrencyEUR, SelectedYears: []int{2024}},
	})
	if err != nil {
		t.Fatalf("SubmitJob: %v", err)
	}
	<-started

	// Cross-owner checks while active.
	if err := mgr.PauseJob(context.Background(), job.ID, "bob"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("cross-owner PauseJob = %v, want ErrForbidden", err)
	}
	if err := mgr.ResumeJob(context.Background(), job.ID, "bob", creds); !errors.Is(err, ErrForbidden) {
		t.Fatalf("cross-owner ResumeJob = %v, want ErrForbidden", err)
	}
	if err := mgr.CancelJob(context.Background(), job.ID, "bob"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("cross-owner CancelJob = %v, want ErrForbidden", err)
	}

	close(release)
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := mgr.WaitJob(waitCtx, job.ID); err != nil {
		t.Fatalf("WaitJob: %v", err)
	}

	if err := mgr.RetryFailed(context.Background(), job.ID, "bob", creds); !errors.Is(err, ErrForbidden) {
		t.Fatalf("cross-owner RetryFailed = %v, want ErrForbidden", err)
	}

	// Audit logs.
	if strings.Contains(logBuf.String(), secretPassword) {
		t.Fatalf("password leaked into logs: %s", logBuf.String())
	}

	// Audit all SQLite tables directly.
	assertTableContainsNoSecret(t, s.DB(), "jobs", secretPassword)
	assertTableContainsNoSecret(t, s.DB(), "job_items", secretPassword)
	assertTableContainsNoSecret(t, s.DB(), "company_cache", secretPassword)
}

func assertTableContainsNoSecret(t *testing.T, db *sql.DB, table, secret string) {
	t.Helper()
	rows, err := db.Query("SELECT * FROM " + table)
	if err != nil {
		t.Fatalf("query table %s: %v", table, err)
	}
	defer func() { _ = rows.Close() }()

	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns for %s: %v", table, err)
	}
	raw := make([]sql.RawBytes, len(cols))
	dest := make([]any, len(cols))
	for i := range raw {
		dest[i] = &raw[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			t.Fatalf("scan %s: %v", table, err)
		}
		for i, val := range raw {
			if strings.Contains(string(val), secret) {
				t.Fatalf("password found in SQLite table %s column %s", table, cols[i])
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows error on %s: %v", table, err)
	}
}
