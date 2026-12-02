package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/config"
	"github.com/dusaan-m/scoring-scraper/internal/crypto"
	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/store"
)

func TestRunWithContextServesHealthz(t *testing.T) {
	server := startTestServer(t, testConfig(t, 0))

	response, err := http.Get("http://" + server.addr + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	var body map[string]string
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("decode /healthz response: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("/healthz response = %v, want status ok", body)
	}
}

func TestRunWithContextRecoversInterruptedJobsOnStartup(t *testing.T) {
	cfg := testConfig(t, 0)
	createPreexistingJob(t, cfg.DBPath, "running-job", domain.JobStatusRunning, time.Now().Add(-time.Hour))
	startTestServer(t, cfg)

	dataStore, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer dataStore.Close()
	job, err := dataStore.GetJob(context.Background(), "running-job")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != domain.JobStatusInterrupted {
		t.Fatalf("recovered job status = %q, want %q", job.Status, domain.JobStatusInterrupted)
	}
}

func TestRunWithContextStartsRetentionJanitor(t *testing.T) {
	cfg := testConfig(t, 1)
	createPreexistingJob(t, cfg.DBPath, "expired-job", domain.JobStatusCompleted, time.Now().Add(-48*time.Hour))
	startTestServer(t, cfg)

	dataStore, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer dataStore.Close()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, err := dataStore.GetJob(context.Background(), "expired-job")
		if errors.Is(err, store.ErrNotFound) {
			return
		}
		if err != nil {
			t.Fatalf("check expired job: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("retention janitor did not delete the expired job")
}

func TestRunWithContextCancelsGracefully(t *testing.T) {
	server := startTestServer(t, testConfig(t, 0))
	if err := server.stop(); err != nil {
		t.Fatalf("server shutdown: %v", err)
	}
}

func TestRunWithContextGracefulShutdownWithOpenSSE(t *testing.T) {
	cfg := testConfig(t, 0)
	createPreexistingJob(t, cfg.DBPath, "sse-job", domain.JobStatusCompleted, time.Now().Add(-time.Minute))
	server := startTestServer(t, cfg)

	sessions, err := crypto.NewSessionManager(cfg.SessionSecret, false)
	if err != nil {
		t.Fatal(err)
	}
	token, err := sessions.Seal(crypto.SessionPayload{
		Username:  "test-owner",
		Password:  "secret",
		IssuedAt:  time.Now(),
		ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodGet, "http://"+server.addr+"/jobs/sse-job/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.AddCookie(&http.Cookie{Name: crypto.SessionCookieName, Value: token})

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	if !scanner.Scan() {
		t.Fatalf("expected initial SSE line, err=%v", scanner.Err())
	}

	started := time.Now()
	if err := server.stop(); err != nil {
		t.Fatalf("server shutdown with open SSE: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("server shutdown with open SSE took %v, want < 3s", elapsed)
	}
}

type testServer struct {
	addr string
	stop func() error
}

func startTestServer(t *testing.T, cfg config.Config) testServer {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	listening := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- runWithContext(ctx, cfg, func(addr string) {
			listening <- addr
		})
	}()

	var addr string
	select {
	case addr = <-listening:
	case err := <-done:
		cancel()
		t.Fatalf("server exited before listening: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timed out waiting for server to listen")
	}

	var once sync.Once
	var result error
	stop := func() error {
		once.Do(func() {
			cancel()
			select {
			case result = <-done:
			case <-time.After(20 * time.Second):
				result = errors.New("timed out waiting for server shutdown")
			}
		})
		return result
	}
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Errorf("stop test server: %v", err)
		}
	})
	return testServer{addr: addr, stop: stop}
}

func testConfig(t *testing.T, retentionDays int) config.Config {
	t.Helper()
	dir := t.TempDir()
	return config.Config{
		AppEnv:         "test",
		Port:           0,
		BaseURL:        "https://example.test",
		SessionSecret:  "server-test-secret",
		DataDir:        filepath.Join(dir, "data"),
		DBPath:         filepath.Join(dir, "db", "server.db"),
		ScoringBaseURL: "https://scoring.example.test",
		RetentionDays:  retentionDays,
	}
}

func createPreexistingJob(t *testing.T, dbPath, id string, status domain.JobStatus, updated time.Time) {
	t.Helper()
	dataStore, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	job := &domain.Job{
		ID: id, OwnerUsername: "test-owner", Status: status,
		Currency: domain.CurrencyEUR, CreatedAt: updated, UpdatedAt: updated,
	}
	if err := dataStore.CreateJob(context.Background(), job); err != nil {
		_ = dataStore.Close()
		t.Fatalf("create pre-existing job: %v", err)
	}
	if err := dataStore.Close(); err != nil {
		t.Fatalf("close fixture store: %v", err)
	}
}
