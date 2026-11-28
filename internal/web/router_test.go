package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/config"
	"github.com/dusaan-m/scoring-scraper/internal/crypto"
	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/store"
)

func TestRouterSessionResponseDoesNotExposePassword(t *testing.T) {
	_, manager, router := newTestRouter(t)
	const password = "never-return-this-password"
	request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	addSessionCookie(t, request, manager, crypto.SessionPayload{
		Username: "alice", Email: "alice@example.com", Password: password,
		ExpiresAt: time.Now().Add(time.Hour),
	})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), password) || strings.Contains(strings.ToLower(recorder.Body.String()), "password") {
		t.Fatalf("session response exposed password data: %s", recorder.Body.String())
	}
	var response map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response["username"] != "alice" || response["email"] != "alice@example.com" {
		t.Errorf("session response = %v", response)
	}
}

func TestRouterJobAccessOwnerIsolationAndNotFound(t *testing.T) {
	dataStore, manager, router := newTestRouter(t)
	ctx := context.Background()
	for _, job := range []*domain.Job{
		{ID: "owned", OwnerUsername: "alice", Status: domain.JobStatusCompleted},
		{ID: "other", OwnerUsername: "bob", Status: domain.JobStatusCompleted},
	} {
		if err := dataStore.CreateJob(ctx, job); err != nil {
			t.Fatalf("CreateJob(%q): %v", job.ID, err)
		}
	}

	for _, tc := range []struct {
		id         string
		wantStatus int
	}{
		{id: "missing", wantStatus: http.StatusNotFound},
		{id: "other", wantStatus: http.StatusForbidden},
		{id: "owned", wantStatus: http.StatusOK},
	} {
		t.Run(tc.id, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/jobs/"+tc.id, nil)
			addSessionCookie(t, request, manager, crypto.SessionPayload{
				Username: "alice", ExpiresAt: time.Now().Add(time.Hour),
			})
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			if recorder.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, tc.wantStatus, recorder.Body.String())
			}
			if tc.wantStatus == http.StatusOK {
				var job domain.Job
				if err := json.Unmarshal(recorder.Body.Bytes(), &job); err != nil {
					t.Fatalf("decode job response: %v", err)
				}
				if job.ID != tc.id || job.OwnerUsername != "alice" {
					t.Errorf("job response = %+v", job)
				}
			}
		})
	}
}

func TestRouterHealthzReflectsDatabaseState(t *testing.T) {
	dataStore, _, router := newTestRouter(t)
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"status":"ok"`) {
		t.Fatalf("open DB response = %d %q", recorder.Code, recorder.Body.String())
	}
	if err := dataStore.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), `"status":"error"`) {
		t.Fatalf("closed DB response = %d %q", recorder.Code, recorder.Body.String())
	}
}

func newTestRouter(t *testing.T) (*store.Store, *crypto.SessionManager, http.Handler) {
	t.Helper()
	dataStore, err := store.Open(filepath.Join(t.TempDir(), "web-test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dataStore.Close() })
	manager, err := crypto.NewSessionManager("web-router-test-secret", false)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		AppEnv:  "development",
		BaseURL: "https://scoring.milivojevic.tech",
	}
	return dataStore, manager, NewRouter(Dependencies{
		Config: cfg, Store: dataStore, Sessions: manager,
	})
}

func addSessionCookie(t *testing.T, request *http.Request, manager *crypto.SessionManager, payload crypto.SessionPayload) {
	t.Helper()
	recorder := httptest.NewRecorder()
	if err := manager.SetSessionCookie(recorder, payload, false); err != nil {
		t.Fatal(err)
	}
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == crypto.SessionCookieName {
			request.AddCookie(cookie)
			return
		}
	}
	t.Fatal("session cookie was not created")
}
