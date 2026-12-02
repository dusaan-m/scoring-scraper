package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/config"
	"github.com/dusaan-m/scoring-scraper/internal/crypto"
	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/email"
	"github.com/dusaan-m/scoring-scraper/internal/scraper"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/worker"
	"github.com/xuri/excelize/v2"
)

type mockScraperClient struct {
	mu          sync.Mutex
	username    string
	password    string
	loginErr    error
	scrapeCalls atomic.Int32
	scrapeDelay time.Duration
	results     map[string]*scraper.ScrapeResult
	scrapeErr   map[string]error
}

func (m *mockScraperClient) Login(_ context.Context) error {
	if m.loginErr != nil {
		return m.loginErr
	}
	if m.username == "" || m.password == "" {
		return scraper.ErrInvalidCredentials
	}
	return nil
}

func (m *mockScraperClient) ScrapeCompany(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
	m.scrapeCalls.Add(1)
	if m.scrapeDelay > 0 {
		select {
		case <-time.After(m.scrapeDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err, ok := m.scrapeErr[req.Query]; ok {
		return nil, err
	}
	if res, ok := m.results[req.Query]; ok {
		return res, nil
	}

	num := func(v float64) *float64 { return &v }
	return &scraper.ScrapeResult{
		Search: scraper.SearchResult{
			CompanyURL:   "http://www.scoring.rs/Firma/Test_" + req.Query + "_1001",
			Slug:         "Test_" + req.Query + "_1001",
			InternalID:   "1001",
			ResolvedName: "Resolved " + req.Query,
			FullName:     "Resolved " + req.Query + " DOO",
			MB:           req.Query,
			PIB:          "100282463",
		},
		Currency: req.Currency,
		Skraceni: domain.FinancialTable{
			"Poslovni prihodi": {
				2024: {Raw: "120.000,00", Numeric: num(120000)},
				2023: {Raw: "100.000,00", Numeric: num(100000)},
			},
			"EBITDA": {
				2024: {Raw: "24.000,00", Numeric: num(24000)},
				2023: {Raw: "20.000,00", Numeric: num(20000)},
			},
			"Neto rezultat": {
				2024: {Raw: "15.000,00", Numeric: num(15000)},
				2023: {Raw: "12.000,00", Numeric: num(12000)},
			},
			"Broj zaposlenih": {
				2024: {Raw: "25", Numeric: num(25)},
				2023: {Raw: "20", Numeric: num(20)},
			},
			"Scoring": {
				2024: {Raw: "AA"},
				2023: {Raw: "AA"},
			},
		},
		Kompletni: domain.FinancialTable{
			"Neto dug / EBITDA": {
				2024: {Raw: "1,25", Numeric: num(1.25)},
				2023: {Raw: "1,40", Numeric: num(1.40)},
			},
		},
		Network: &domain.NetworkData{
			Owners: []domain.Owner{
				{Name: "Marko Petrovic", EntityType: "Person", Percent: num(100), RawPercent: "100%"},
			},
			Directors:       []string{"Jelena Jovanovic (Direktor)"},
			RelatedEntities: []string{"Sestrinska Firma DOO (Related)"},
		},
		HasFinancialData: true,
	}, nil
}

type webTestEnv struct {
	store    *store.Store
	sessions *crypto.SessionManager
	hub      *worker.Hub
	manager  *worker.Manager
	router   http.Handler
	client   *mockScraperClient
}

type stubSMTPChecker struct {
	status email.SMTPStatus
}

func (s stubSMTPChecker) SMTPStatus() email.SMTPStatus {
	return s.status
}

func newFullWebTestEnv(t *testing.T, mockClient *mockScraperClient) *webTestEnv {
	return newFullWebTestEnvWithSMTP(t, mockClient, stubSMTPChecker{
		status: email.SMTPStatus{Configured: true, Verified: true, Ready: true},
	})
}

func newFullWebTestEnvWithSMTP(t *testing.T, mockClient *mockScraperClient, smtpChecker SMTPChecker) *webTestEnv {
	t.Helper()
	dataDir := t.TempDir()
	dataStore, err := store.Open(filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dataStore.Close() })

	sessions, err := crypto.NewSessionManager("phase5-super-secret-key-for-testing-32bytes", false)
	if err != nil {
		t.Fatal(err)
	}
	hub := worker.NewHub(worker.HubConfig{HeartbeatInterval: 100 * time.Millisecond})

	if mockClient == nil {
		mockClient = &mockScraperClient{}
	}
	factory := func(username, password string) (worker.ScraperClient, error) {
		mockClient.mu.Lock()
		mockClient.username = username
		mockClient.password = password
		mockClient.mu.Unlock()
		return mockClient, nil
	}

	mgr, err := worker.NewManager(worker.ManagerConfig{
		Store:              dataStore,
		Hub:                hub,
		ClientFactory:      factory,
		DataDir:            dataDir,
		WorkersPerJob:      2,
		MaxGlobalWorkers:   4,
		FinancialsCacheTTL: 168 * time.Hour,
		OwnershipCacheTTL:  168 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = mgr.Shutdown(ctx)
	})

	cfg := config.Config{
		AppEnv:                  "development",
		BaseURL:                 "https://scoring.milivojevic.tech",
		DataDir:                 dataDir,
		ScraperWorkersPerJob:    2,
		ScraperMaxGlobalWorkers: 4,
		CacheFinancialsTTLHours: 168,
		CacheOwnershipTTLHours:  168,
	}

	router := NewRouter(Dependencies{
		Config:        cfg,
		Store:         dataStore,
		Sessions:      sessions,
		Hub:           hub,
		Manager:       mgr,
		SMTP:          smtpChecker,
		ClientFactory: factory,
	})

	return &webTestEnv{
		store:    dataStore,
		sessions: sessions,
		hub:      hub,
		manager:  mgr,
		router:   router,
		client:   mockClient,
	}
}

func addAuthAndCSRF(t *testing.T, req *http.Request, sessions *crypto.SessionManager, username, password, emailAddr string) string {
	t.Helper()
	if username != "" {
		addSessionCookie(t, req, sessions, crypto.SessionPayload{
			Username:  username,
			Password:  password,
			IssuedAt:  time.Now(),
			ExpiresAt: time.Now().Add(time.Hour),
		})
	}
	csrf := "test-csrf-token-value"
	req.AddCookie(&http.Cookie{Name: crypto.CSRFCookieName, Value: csrf})
	req.Header.Set("X-CSRF-Token", csrf)
	req.Host = "localhost:8080"
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		req.Header.Set("Origin", "http://localhost:8080")
	}
	return csrf
}

func TestStaticAssetsAndThemeLayout(t *testing.T) {
	env := newFullWebTestEnv(t, nil)

	for _, path := range []string{
		"/static/css/output.css",
		"/static/js/htmx.min.js",
		"/static/js/alpine.min.js",
		"/static/js/app.js",
		"/static/icons/favicon.svg",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("GET %s = %d (len %d), want 200 non-empty", path, rec.Code, rec.Body.Len())
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.AddCookie(&http.Cookie{Name: ThemeCookieName, Value: "dark"})
	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /login = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `<html lang="en" class="dark">`) {
		t.Fatalf("dark theme cookie did not render dark class on html element")
	}

	// Styled 404 for unknown web routes (unauthenticated + authenticated) vs plain 404 for /api/*
	nfReq := httptest.NewRequest(http.MethodGet, "/does-not-exist", nil)
	nfRec := httptest.NewRecorder()
	env.router.ServeHTTP(nfRec, nfReq)
	if nfRec.Code != http.StatusNotFound || !strings.Contains(nfRec.Body.String(), "Page not found") || !strings.Contains(nfRec.Body.String(), "Go to Sign in") {
		t.Fatalf("unauthenticated 404 = %d body=%s", nfRec.Code, nfRec.Body.String())
	}

	authNFReq := httptest.NewRequest(http.MethodGet, "/does-not-exist", nil)
	addAuthAndCSRF(t, authNFReq, env.sessions, "alice", "pw", "alice@example.com")
	authNFRec := httptest.NewRecorder()
	env.router.ServeHTTP(authNFRec, authNFReq)
	if authNFRec.Code != http.StatusNotFound || !strings.Contains(authNFRec.Body.String(), "Page not found") || !strings.Contains(authNFRec.Body.String(), "Back to Workspace") {
		t.Fatalf("authenticated 404 = %d body=%s", authNFRec.Code, authNFRec.Body.String())
	}

	apiNFReq := httptest.NewRequest(http.MethodGet, "/api/unknown-endpoint", nil)
	addAuthAndCSRF(t, apiNFReq, env.sessions, "alice", "pw", "alice@example.com")
	apiNFRec := httptest.NewRecorder()
	env.router.ServeHTTP(apiNFRec, apiNFReq)
	if apiNFRec.Code != http.StatusNotFound || strings.Contains(apiNFRec.Body.String(), "<!DOCTYPE html>") {
		t.Fatalf("API 404 = %d body=%s", apiNFRec.Code, apiNFRec.Body.String())
	}
}

func TestAuthLoginLogoutAndZeroPasswordLeakage(t *testing.T) {
	const secretPass = "super-secret-password-999"
	mock := &mockScraperClient{loginErr: scraper.ErrInvalidCredentials}
	env := newFullWebTestEnv(t, mock)

	// Unauthenticated redirect vs HTMX redirect
	unauthReq := httptest.NewRequest(http.MethodGet, "/", nil)
	unauthRec := httptest.NewRecorder()
	env.router.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusFound || unauthRec.Header().Get("Location") != "/login" {
		t.Fatalf("unauthenticated GET / = %d Location=%q", unauthRec.Code, unauthRec.Header().Get("Location"))
	}

	htmxReq := httptest.NewRequest(http.MethodGet, "/", nil)
	htmxReq.Header.Set("HX-Request", "true")
	htmxRec := httptest.NewRecorder()
	env.router.ServeHTTP(htmxRec, htmxReq)
	if htmxRec.Code != http.StatusUnauthorized || htmxRec.Header().Get("HX-Redirect") != "/login" {
		t.Fatalf("unauthenticated HTMX GET / = %d HX-Redirect=%q", htmxRec.Code, htmxRec.Header().Get("HX-Redirect"))
	}

	// GET /login sets CSRF cookie & hidden input
	getLogin := httptest.NewRequest(http.MethodGet, "/login", nil)
	getRec := httptest.NewRecorder()
	env.router.ServeHTTP(getRec, getLogin)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /login = %d", getRec.Code)
	}
	csrfCookie := responseCookie(t, getRec, crypto.CSRFCookieName)

	// Failed login: must return 401, NOT echo password, and STILL include CSRF token in re-rendered form
	form := url.Values{
		"_csrf":       {csrfCookie.Value},
		"username":    {"alice"},
		"password":    {secretPass},
		"remember_me": {"true"},
	}
	failReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/login", strings.NewReader(form.Encode()))
	failReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	failReq.Header.Set("Origin", "http://localhost:8080")
	failReq.AddCookie(csrfCookie)
	failRec := httptest.NewRecorder()
	env.router.ServeHTTP(failRec, failReq)

	if failRec.Code != http.StatusUnauthorized {
		t.Fatalf("failed POST /login status = %d, want 401", failRec.Code)
	}
	failBody := failRec.Body.String()
	if strings.Contains(failBody, secretPass) {
		t.Fatalf("failed login response leaked password!")
	}
	if !strings.Contains(failBody, "Invalid scoring.rs username or password") {
		t.Fatalf("failed login response missing error message")
	}
	if !strings.Contains(failBody, fmt.Sprintf(`name="_csrf" value="%s"`, csrfCookie.Value)) {
		t.Fatalf("failed login re-render missing CSRF hidden token")
	}

	// Successful login
	mock.loginErr = nil
	okReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/login", strings.NewReader(form.Encode()))
	okReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	okReq.Header.Set("Origin", "http://localhost:8080")
	okReq.AddCookie(csrfCookie)
	okRec := httptest.NewRecorder()
	env.router.ServeHTTP(okRec, okReq)

	if okRec.Code != http.StatusSeeOther || okRec.Header().Get("Location") != "/" {
		t.Fatalf("successful POST /login = %d Location=%q", okRec.Code, okRec.Header().Get("Location"))
	}
	sessionCookie := responseCookie(t, okRec, crypto.SessionCookieName)
	if !sessionCookie.HttpOnly {
		t.Errorf("session cookie should be HttpOnly")
	}

	// Authenticated workspace access
	wsReq := httptest.NewRequest(http.MethodGet, "/", nil)
	wsReq.AddCookie(sessionCookie)
	wsRec := httptest.NewRecorder()
	env.router.ServeHTTP(wsRec, wsReq)
	if wsRec.Code != http.StatusOK || !strings.Contains(wsRec.Body.String(), "New Scrape Workspace") {
		t.Fatalf("authenticated GET / = %d", wsRec.Code)
	}
	if strings.Contains(wsRec.Body.String(), secretPass) {
		t.Fatalf("workspace HTML leaked password!")
	}

	// Logout clears cookie
	logoutForm := url.Values{"_csrf": {csrfCookie.Value}}
	outReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/logout", strings.NewReader(logoutForm.Encode()))
	outReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	outReq.Header.Set("Origin", "http://localhost:8080")
	outReq.AddCookie(csrfCookie)
	outReq.AddCookie(sessionCookie)
	outRec := httptest.NewRecorder()
	env.router.ServeHTTP(outRec, outReq)
	if outRec.Code != http.StatusSeeOther || !strings.HasPrefix(outRec.Header().Get("Location"), "/login") {
		t.Fatalf("POST /logout = %d Location=%q", outRec.Code, outRec.Header().Get("Location"))
	}
	cleared := responseCookie(t, outRec, crypto.SessionCookieName)
	if cleared.MaxAge >= 0 {
		t.Errorf("logout cookie MaxAge = %d, want < 0", cleared.MaxAge)
	}
}

func TestWorkspaceUploadRemapETAJobSubmitAndClone(t *testing.T) {
	const secretPass = "pw-never-leaked-in-db-or-html"
	env := newFullWebTestEnv(t, nil)

	// Pre-seed cache for 00006666 in EUR to test cache-aware ETA
	now := time.Now().UTC()
	if err := env.store.UpsertCachedCompany(context.Background(), &domain.CachedCompany{
		MB:                  "00006666",
		Currency:            "EUR",
		SkraceniJSON:        `{"Poslovni prihodi":{"2024":{"raw":"100,00","numeric":100}}}`,
		FinancialsFetchedAt: &now,
		UpdatedAt:           now,
	}); err != nil {
		t.Fatal(err)
	}

	// Upload real fixture CSV (5 rows subset so test executes fast, still testing sep=, and ="00006666")
	fixtureBytes, err := os.ReadFile(filepath.Join("..", "input", "testdata", "Pretraga_8.7.2025._12_09.csv"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(fixtureBytes), "\n")
	smallCSV := strings.Join(lines[:7], "\n") // sep=, + header + 5 rows

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("_csrf", "test-csrf-token-value")
	part, err := writer.CreateFormFile("file", "Pretraga_8.7.2025._12_09.csv")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(part, smallCSV)
	_ = writer.Close()

	upReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/workspace/upload", &body)
	addAuthAndCSRF(t, upReq, env.sessions, "alice", secretPass, "alice@example.com")
	upReq.Header.Del("X-CSRF-Token") // test multipart _csrf field!
	upReq.Header.Set("Content-Type", writer.FormDataContentType())
	upRec := httptest.NewRecorder()
	env.router.ServeHTTP(upRec, upReq)

	if upRec.Code != http.StatusOK {
		t.Fatalf("POST /workspace/upload = %d: %s", upRec.Code, upRec.Body.String())
	}
	upHTML := upRec.Body.String()
	if !strings.Contains(upHTML, "00006666") || !strings.Contains(upHTML, "Cache hits:") {
		t.Fatalf("upload response missing 00006666 or ETA cache hits")
	}

	uploadID := extractRegex(t, upHTML, `"upload_id":"([^"]+)"`)
	if uploadID == "" {
		t.Fatalf("could not extract upload_id from response")
	}

	// Cache-aware ETA check: EUR should report 1 cache hit, force_fresh=true should report 0
	etaForm := url.Values{
		"upload_id":   {uploadID},
		"mb_column":   {"MB"},
		"naziv_column": {"Naziv"},
		"currency":    {"EUR"},
		"categories":  {"Poslovni prihodi"},
		"force_fresh": {"false"},
	}
	etaReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/workspace/eta", strings.NewReader(etaForm.Encode()))
	addAuthAndCSRF(t, etaReq, env.sessions, "alice", secretPass, "alice@example.com")
	etaReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	etaRec := httptest.NewRecorder()
	env.router.ServeHTTP(etaRec, etaReq)
	if etaRec.Code != http.StatusOK || !strings.Contains(etaRec.Body.String(), `>1<`) {
		t.Fatalf("ETA with cache = %d body=%s", etaRec.Code, etaRec.Body.String())
	}

	etaForm.Set("force_fresh", "true")
	etaFreshReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/workspace/eta", strings.NewReader(etaForm.Encode()))
	addAuthAndCSRF(t, etaFreshReq, env.sessions, "alice", secretPass, "alice@example.com")
	etaFreshReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	etaFreshRec := httptest.NewRecorder()
	env.router.ServeHTTP(etaFreshRec, etaFreshReq)
	if etaFreshRec.Code != http.StatusOK || !strings.Contains(etaFreshRec.Body.String(), `Cache hits:`) {
		t.Fatalf("ETA force_fresh = %d", etaFreshRec.Code)
	}

	// Explicit column remap clearing Naziv column
	remapForm := url.Values{
		"upload_id":    {uploadID},
		"mb_column":    {"MB"},
		"naziv_column": {""},
		"currency":     {"EUR"},
		"categories":   {"Poslovni prihodi"},
	}
	remapReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/workspace/remap", strings.NewReader(remapForm.Encode()))
	addAuthAndCSRF(t, remapReq, env.sessions, "alice", secretPass, "alice@example.com")
	remapReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	remapRec := httptest.NewRecorder()
	env.router.ServeHTTP(remapRec, remapReq)
	if remapRec.Code != http.StatusOK || !strings.Contains(remapRec.Body.String(), `data-naziv=""`) || !strings.Contains(remapRec.Body.String(), `hx-swap-oob="outerHTML"`) {
		t.Fatalf("POST /workspace/remap failed: code=%d body=%s", remapRec.Code, remapRec.Body.String())
	}

	// Cross-user staged upload access must be 403 Forbidden
	bobReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/workspace/eta", strings.NewReader(etaForm.Encode()))
	addAuthAndCSRF(t, bobReq, env.sessions, "bob", "bobpass", "bob@example.com")
	bobReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	bobRec := httptest.NewRecorder()
	env.router.ServeHTTP(bobRec, bobReq)
	if bobRec.Code != http.StatusForbidden {
		t.Fatalf("cross-user ETA access = %d, want 403", bobRec.Code)
	}

	// Submit job
	jobForm := url.Values{
		"upload_id":       {uploadID},
		"mb_column":       {"MB"},
		"naziv_column":    {"Naziv"},
		"currency":        {"EUR"},
		"years":           {"2024", "2023"},
		"categories":      {"Poslovni prihodi", "EBITDA", "Ownership"},
		"enrich_original": {"true"},
		"include_derived": {"true"},
		"email_enabled":   {"true"},
		"email_recipients": {"alice@example.com"},
		"email_on_success": {"true"},
	}
	createReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/jobs", strings.NewReader(jobForm.Encode()))
	addAuthAndCSRF(t, createReq, env.sessions, "alice", secretPass, "alice@example.com")
	createReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	createReq.Header.Set("HX-Request", "true")
	createRec := httptest.NewRecorder()
	env.router.ServeHTTP(createRec, createReq)

	if createRec.Code != http.StatusOK {
		t.Fatalf("POST /jobs = %d: %s", createRec.Code, createRec.Body.String())
	}
	hxRedirect := createRec.Header().Get("HX-Redirect")
	if !strings.HasPrefix(hxRedirect, "/jobs/") {
		t.Fatalf("HX-Redirect = %q, want /jobs/...", hxRedirect)
	}
	jobID := strings.TrimPrefix(hxRedirect, "/jobs/")

	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := env.manager.WaitJob(waitCtx, jobID); err != nil {
		t.Fatalf("WaitJob(%s): %v", jobID, err)
	}

	// Verify clone pre-populates configuration
	cloneReq := httptest.NewRequest(http.MethodGet, "/?clone="+jobID, nil)
	addAuthAndCSRF(t, cloneReq, env.sessions, "alice", secretPass, "alice@example.com")
	cloneRec := httptest.NewRecorder()
	env.router.ServeHTTP(cloneRec, cloneReq)
	if cloneRec.Code != http.StatusOK || !strings.Contains(cloneRec.Body.String(), "Cloned configuration") {
		t.Fatalf("GET /?clone=%s failed: %d", jobID, cloneRec.Code)
	}

	// Verify zero password leakage in SQLite tables
	for _, table := range []string{"jobs", "job_items", "company_cache", "user_presets"} {
		rows, err := env.store.DB().Query("SELECT * FROM " + table)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			_ = rows.Scan(ptrs...)
			for _, v := range vals {
				if strings.Contains(fmt.Sprint(v), secretPass) {
					t.Fatalf("SQLite table %s contains password!", table)
				}
			}
		}
		_ = rows.Close()
	}
}

func TestWorkspaceXLSXMultiSheetAndDirectPaste(t *testing.T) {
	env := newFullWebTestEnv(t, nil)

	// Multi-sheet XLSX
	wb := excelize.NewFile()
	_ = wb.SetSheetName("Sheet1", "FirstSheet")
	_ = wb.SetCellValue("FirstSheet", "A1", "MB")
	_ = wb.SetCellValue("FirstSheet", "A2", "00006666")
	_, _ = wb.NewSheet("SecondSheet")
	_ = wb.SetCellValue("SecondSheet", "A1", "Naziv")
	_ = wb.SetCellValue("SecondSheet", "A2", "Hotel Mir")
	var xlsxBuf bytes.Buffer
	if err := wb.Write(&xlsxBuf); err != nil {
		t.Fatal(err)
	}
	_ = wb.Close()

	var mpBody bytes.Buffer
	mw := multipart.NewWriter(&mpBody)
	p, _ := mw.CreateFormFile("file", "companies.xlsx")
	_, _ = p.Write(xlsxBuf.Bytes())
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/workspace/upload", &mpBody)
	addAuthAndCSRF(t, upReq, env.sessions, "alice", "pw", "alice@example.com")
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	env.router.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusOK || !strings.Contains(upRec.Body.String(), "SecondSheet") {
		t.Fatalf("XLSX upload failed: %d", upRec.Code)
	}

	uploadID := extractRegex(t, upRec.Body.String(), `"upload_id":"([^"]+)"`)
	remapForm := url.Values{
		"upload_id": {uploadID},
		"sheet":     {"SecondSheet"},
	}
	remapReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/workspace/remap", strings.NewReader(remapForm.Encode()))
	addAuthAndCSRF(t, remapReq, env.sessions, "alice", "pw", "alice@example.com")
	remapReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	remapRec := httptest.NewRecorder()
	env.router.ServeHTTP(remapRec, remapReq)
	if remapRec.Code != http.StatusOK || !strings.Contains(remapRec.Body.String(), "Hotel Mir") {
		t.Fatalf("XLSX sheet switch failed: %d body=%s", remapRec.Code, remapRec.Body.String())
	}

	// Direct paste
	pasteForm := url.Values{"paste_data": {"00006666\n06186688, Hotel Mir"}}
	pasteReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/workspace/paste", strings.NewReader(pasteForm.Encode()))
	addAuthAndCSRF(t, pasteReq, env.sessions, "alice", "pw", "alice@example.com")
	pasteReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pasteRec := httptest.NewRecorder()
	env.router.ServeHTTP(pasteRec, pasteReq)
	if pasteRec.Code != http.StatusOK || !strings.Contains(pasteRec.Body.String(), "06186688") {
		t.Fatalf("POST /workspace/paste = %d", pasteRec.Code)
	}
}

func TestPresetsCRUDAndCrossUserIsolation(t *testing.T) {
	env := newFullWebTestEnv(t, nil)

	form := url.Values{
		"name":            {"Hospitality Screen"},
		"currency":        {"RSD"},
		"years":           {"2024", "2023"},
		"categories":      {"Poslovni prihodi", "EBITDA"},
		"enrich_original": {"true"},
		"include_derived": {"true"},
	}
	createReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/presets", strings.NewReader(form.Encode()))
	addAuthAndCSRF(t, createReq, env.sessions, "alice", "pw", "alice@example.com")
	createReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	createRec := httptest.NewRecorder()
	env.router.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusOK || !strings.Contains(createRec.Body.String(), "Hospitality Screen") {
		t.Fatalf("POST /presets = %d: %s", createRec.Code, createRec.Body.String())
	}

	listReq := httptest.NewRequest(http.MethodGet, "/presets", nil)
	addAuthAndCSRF(t, listReq, env.sessions, "alice", "pw", "alice@example.com")
	listRec := httptest.NewRecorder()
	env.router.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /presets = %d", listRec.Code)
	}
	var listed struct {
		BuiltIn []domain.Preset `json:"built_in"`
		User    []domain.Preset `json:"user"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.User) != 1 || listed.User[0].Name != "Hospitality Screen" {
		t.Fatalf("listed user presets = %+v", listed.User)
	}
	presetID := listed.User[0].ID

	// Cross-user delete -> 403
	bobDel := httptest.NewRequest(http.MethodDelete, "http://localhost:8080/presets/"+presetID, nil)
	addAuthAndCSRF(t, bobDel, env.sessions, "bob", "pw", "bob@example.com")
	bobRec := httptest.NewRecorder()
	env.router.ServeHTTP(bobRec, bobDel)
	if bobRec.Code != http.StatusForbidden {
		t.Fatalf("bob DELETE preset = %d, want 403", bobRec.Code)
	}

	// Owner delete -> 200
	aliceDel := httptest.NewRequest(http.MethodDelete, "http://localhost:8080/presets/"+presetID, nil)
	addAuthAndCSRF(t, aliceDel, env.sessions, "alice", "pw", "alice@example.com")
	aliceRec := httptest.NewRecorder()
	env.router.ServeHTTP(aliceRec, aliceDel)
	if aliceRec.Code != http.StatusOK || strings.Contains(aliceRec.Body.String(), "Hospitality Screen") {
		t.Fatalf("alice DELETE preset = %d", aliceRec.Code)
	}

	// Missing delete -> 404
	missingDel := httptest.NewRequest(http.MethodDelete, "http://localhost:8080/presets/no-such-id", nil)
	addAuthAndCSRF(t, missingDel, env.sessions, "alice", "pw", "alice@example.com")
	missingRec := httptest.NewRecorder()
	env.router.ServeHTTP(missingRec, missingDel)
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("missing DELETE preset = %d, want 404", missingRec.Code)
	}
}

func TestJobDashboardSSEControlsExplorerHistoryAndDownload(t *testing.T) {
	mock := &mockScraperClient{
		scrapeDelay: 20 * time.Millisecond,
		results: map[string]*scraper.ScrapeResult{
			"00000001": {
				Search: scraper.SearchResult{CompanyURL: "http://www.scoring.rs/Firma/A_1", InternalID: "1", ResolvedName: "Alpha DOO", MB: "00000001"},
				Skraceni: domain.FinancialTable{
					"Poslovni prihodi": {2024: {Raw: "20.000,00", Numeric: ptrFloat(20000)}, 2023: {Raw: "10.000,00", Numeric: ptrFloat(10000)}},
					"EBITDA":           {2024: {Raw: "5.000,00", Numeric: ptrFloat(5000)}, 2023: {Raw: "4.000,00", Numeric: ptrFloat(4000)}},
				},
				HasFinancialData: true,
			},
			"00000002": {
				Search: scraper.SearchResult{CompanyURL: "http://www.scoring.rs/Firma/B_2", InternalID: "2", ResolvedName: "Beta DOO", MB: "00000002"},
				Skraceni: domain.FinancialTable{
					"Poslovni prihodi": {2024: {Raw: "100.000,00", Numeric: ptrFloat(100000)}, 2023: {Raw: "80.000,00", Numeric: ptrFloat(80000)}},
					"EBITDA":           {2024: {Raw: "30.000,00", Numeric: ptrFloat(30000)}, 2023: {Raw: "20.000,00", Numeric: ptrFloat(20000)}},
				},
				HasFinancialData: true,
			},
		},
		scrapeErr: map[string]error{
			"00000003": scraper.ErrCompanyNotFound,
		},
	}
	env := newFullWebTestEnv(t, mock)

	job, err := env.manager.SubmitJob(context.Background(), worker.SubmitJobRequest{
		OwnerUsername:   "alice",
		Credentials:     worker.Credentials{Username: "alice", Password: "pw"},
		SourceFilename:  "portfolio.csv",
		SourceType:      "csv",
		OriginalHeaders: []string{"MB", "Naziv"},
		Companies: []domain.CompanyInput{
			{RowIndex: 1, MB: "00000001", Naziv: "Alpha DOO"},
			{RowIndex: 2, MB: "00000002", Naziv: "Beta DOO"},
			{RowIndex: 3, MB: "00000003", Naziv: "Missing DOO"},
		},
		Config: domain.JobConfig{
			Currency:           "EUR",
			SelectedYears:      []int{2024, 2023},
			SelectedCategories: []string{"Poslovni prihodi", "EBITDA"},
			IncludeDerived:     true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	waitCtx, cancelWait := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelWait()
	if err := env.manager.WaitJob(waitCtx, job.ID); err != nil {
		t.Fatal(err)
	}

	// Dashboard HTML
	dashReq := httptest.NewRequest(http.MethodGet, "/jobs/"+job.ID, nil)
	addAuthAndCSRF(t, dashReq, env.sessions, "alice", "pw", "alice@example.com")
	dashRec := httptest.NewRecorder()
	env.router.ServeHTTP(dashRec, dashReq)
	if dashRec.Code != http.StatusOK || !strings.Contains(dashRec.Body.String(), "portfolio.csv") {
		t.Fatalf("GET /jobs/%s = %d", job.ID, dashRec.Code)
	}

	// SSE endpoint test via real httptest.Server
	ts := httptest.NewServer(env.router)
	defer ts.Close()

	sseCtx, sseCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer sseCancel()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/jobs/"+job.ID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	addAuthAndCSRF(t, sseReq, env.sessions, "alice", "pw", "alice@example.com")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	if !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") ||
		!strings.Contains(sseResp.Header.Get("Cache-Control"), "no-cache") {
		t.Fatalf("SSE headers unexpected: %v", sseResp.Header)
	}
	reader := bufio.NewReader(sseResp.Body)
	var sseLines []string
	for len(sseLines) < 2 {
		line, err := reader.ReadString('\n')
		if err != nil {
			break
		}
		if strings.TrimSpace(line) != "" {
			sseLines = append(sseLines, strings.TrimSpace(line))
		}
	}
	if len(sseLines) < 2 || !strings.HasPrefix(sseLines[0], "event:") || !strings.HasPrefix(sseLines[1], "data:") {
		t.Fatalf("unexpected SSE lines: %v", sseLines)
	}

	// Explorer: numeric sort descending on Poslovni prihodi (col:0) must put 00000002 (100000) before 00000001 (20000)
	expReq := httptest.NewRequest(http.MethodGet, "/jobs/"+job.ID+"/explorer?year=2024&sort=col:0&dir=desc", nil)
	addAuthAndCSRF(t, expReq, env.sessions, "alice", "pw", "alice@example.com")
	expRec := httptest.NewRecorder()
	env.router.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK {
		t.Fatalf("GET explorer = %d", expRec.Code)
	}
	expHTML := expRec.Body.String()
	idxBeta := strings.Index(expHTML, "00000002")
	idxAlpha := strings.Index(expHTML, "00000001")
	if idxBeta < 0 || idxAlpha < 0 || idxBeta > idxAlpha {
		t.Fatalf("numeric sort desc failed: Beta idx=%d Alpha idx=%d", idxBeta, idxAlpha)
	}

	// Explorer analytics view & status filter
	anaReq := httptest.NewRequest(http.MethodGet, "/jobs/"+job.ID+"/explorer?year=analytics&status=success", nil)
	addAuthAndCSRF(t, anaReq, env.sessions, "alice", "pw", "alice@example.com")
	anaRec := httptest.NewRecorder()
	env.router.ServeHTTP(anaRec, anaReq)
	if anaRec.Code != http.StatusOK || !strings.Contains(anaRec.Body.String(), "Revenue CAGR") || strings.Contains(anaRec.Body.String(), "00000003") {
		t.Fatalf("explorer analytics/status filter failed: %d", anaRec.Code)
	}

	// Retry failed via web handler (clear error first so retry succeeds)
	mock.mu.Lock()
	delete(mock.scrapeErr, "00000003")
	mock.mu.Unlock()
	retryReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/jobs/"+job.ID+"/retry-failed", nil)
	addAuthAndCSRF(t, retryReq, env.sessions, "alice", "pw", "alice@example.com")
	retryReq.Header.Set("HX-Request", "true")
	retryRec := httptest.NewRecorder()
	env.router.ServeHTTP(retryRec, retryReq)
	if retryRec.Code != http.StatusOK || retryRec.Header().Get("HX-Redirect") != "/jobs/"+job.ID {
		t.Fatalf("POST retry-failed = %d HX-Redirect=%q", retryRec.Code, retryRec.Header().Get("HX-Redirect"))
	}
	waitCtx2, cancelWait2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelWait2()
	if err := env.manager.WaitJob(waitCtx2, job.ID); err != nil {
		t.Fatal(err)
	}

	// Download completed Excel and verify via excelize
	dlReq := httptest.NewRequest(http.MethodGet, "/download/"+job.ID, nil)
	addAuthAndCSRF(t, dlReq, env.sessions, "alice", "pw", "alice@example.com")
	dlRec := httptest.NewRecorder()
	env.router.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusOK || !strings.Contains(dlRec.Header().Get("Content-Type"), "spreadsheetml") {
		t.Fatalf("GET /download/%s = %d", job.ID, dlRec.Code)
	}
	wb, err := excelize.OpenReader(bytes.NewReader(dlRec.Body.Bytes()))
	if err != nil {
		t.Fatalf("invalid exported xlsx: %v", err)
	}
	_ = wb.Close()

	// Cross-user isolation across all job endpoints
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/jobs/" + job.ID},
		{http.MethodGet, "/jobs/" + job.ID + "/events"},
		{http.MethodGet, "/jobs/" + job.ID + "/controls"},
		{http.MethodPost, "/jobs/" + job.ID + "/pause"},
		{http.MethodPost, "/jobs/" + job.ID + "/resume"},
		{http.MethodPost, "/jobs/" + job.ID + "/cancel"},
		{http.MethodPost, "/jobs/" + job.ID + "/retry-failed"},
		{http.MethodGet, "/jobs/" + job.ID + "/explorer"},
		{http.MethodGet, "/download/" + job.ID},
		{http.MethodDelete, "/jobs/" + job.ID},
		{http.MethodGet, "/?clone=" + job.ID},
	} {
		req := httptest.NewRequest(tc.method, "http://localhost:8080"+tc.path, nil)
		addAuthAndCSRF(t, req, env.sessions, "bob", "bobpw", "bob@example.com")
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("bob %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// History & delete
	histReq := httptest.NewRequest(http.MethodGet, "/history?status=completed&q=portfolio", nil)
	addAuthAndCSRF(t, histReq, env.sessions, "alice", "pw", "alice@example.com")
	histRec := httptest.NewRecorder()
	env.router.ServeHTTP(histRec, histReq)
	if histRec.Code != http.StatusOK || !strings.Contains(histRec.Body.String(), "portfolio.csv") {
		t.Fatalf("GET /history = %d", histRec.Code)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "http://localhost:8080/jobs/"+job.ID, nil)
	addAuthAndCSRF(t, delReq, env.sessions, "alice", "pw", "alice@example.com")
	delReq.Header.Set("HX-Request", "true")
	delRec := httptest.NewRecorder()
	env.router.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE /jobs/%s = %d", job.ID, delRec.Code)
	}
}

func TestPauseResumeAndPartialOnDemandDownload(t *testing.T) {
	mock := &mockScraperClient{scrapeDelay: 50 * time.Millisecond}
	env := newFullWebTestEnv(t, mock)

	// Create an interrupted job directly to test resume from checkpoint + on-demand partial download
	job := &domain.Job{
		ID:                 "int-job-1",
		OwnerUsername:      "alice",
		Status:             domain.JobStatusInterrupted,
		SourceFilename:     "partial.csv",
		Currency:           "EUR",
		SelectedYears:      []int{2024},
		SelectedCategories: []string{"Poslovni prihodi"},
		TotalRows:          2,
		UniqueCompanies:    2,
		ProcessedCount:     1,
		SuccessCount:       1,
	}
	if err := env.store.CreateJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CreateJobItems(context.Background(), []domain.JobItem{
		{
			JobID:          job.ID,
			RowIndex:       1,
			MB:             "00006666",
			Naziv:          "Done Corp",
			Status:         domain.JobItemStatusSuccess,
			FinancialsJSON: `{"Poslovni prihodi":{"2024":{"raw":"50.000,00","numeric":50000}}}`,
		},
		{
			JobID:    job.ID,
			RowIndex: 2,
			MB:       "06186688",
			Naziv:    "Pending Corp",
			Status:   domain.JobItemStatusPending,
		},
	}); err != nil {
		t.Fatal(err)
	}

	// On-demand partial download works even with empty ResultXlsxPath
	dlReq := httptest.NewRequest(http.MethodGet, "/download/"+job.ID, nil)
	addAuthAndCSRF(t, dlReq, env.sessions, "alice", "pw", "alice@example.com")
	dlRec := httptest.NewRecorder()
	env.router.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusOK {
		t.Fatalf("on-demand partial download = %d: %s", dlRec.Code, dlRec.Body.String())
	}
	wb, err := excelize.OpenReader(bytes.NewReader(dlRec.Body.Bytes()))
	if err != nil {
		t.Fatalf("invalid partial xlsx: %v", err)
	}
	_ = wb.Close()

	// Resume interrupted job via web handler
	resReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/jobs/"+job.ID+"/resume", nil)
	addAuthAndCSRF(t, resReq, env.sessions, "alice", "pw", "alice@example.com")
	resReq.Header.Set("HX-Request", "true")
	resRec := httptest.NewRecorder()
	env.router.ServeHTTP(resRec, resReq)
	if resRec.Code != http.StatusOK || resRec.Header().Get("HX-Redirect") != "/jobs/"+job.ID {
		t.Fatalf("POST resume interrupted = %d HX-Redirect=%q", resRec.Code, resRec.Header().Get("HX-Redirect"))
	}

	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := env.manager.WaitJob(waitCtx, job.ID); err != nil {
		t.Fatal(err)
	}
	finished, err := env.store.GetJob(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != domain.JobStatusCompleted || finished.ProcessedCount != 2 {
		t.Fatalf("resumed job status=%s processed=%d, want completed/2", finished.Status, finished.ProcessedCount)
	}
}

func TestExampleCSVDownload(t *testing.T) {
	mock := &mockScraperClient{}
	env := newFullWebTestEnv(t, mock)

	csvReq := httptest.NewRequest(http.MethodGet, "/example-csv", nil)
	addAuthAndCSRF(t, csvReq, env.sessions, "alice", "pw", "alice@example.com")
	csvRec := httptest.NewRecorder()
	env.router.ServeHTTP(csvRec, csvReq)
	if csvRec.Code != http.StatusOK || !strings.Contains(csvRec.Body.String(), "00006666") {
		t.Fatalf("GET /example-csv = %d", csvRec.Code)
	}
}

func TestLiveJobPauseResumeCancelAndActiveDeleteConflict(t *testing.T) {
	mock := &mockScraperClient{scrapeDelay: 120 * time.Millisecond}
	env := newFullWebTestEnv(t, mock)

	job, err := env.manager.SubmitJob(context.Background(), worker.SubmitJobRequest{
		OwnerUsername:  "alice",
		Credentials:    worker.Credentials{Username: "alice", Password: "pw"},
		SourceFilename: "live-control.csv",
		SourceType:     "csv",
		Companies: []domain.CompanyInput{
			{RowIndex: 1, MB: "00000001", Naziv: "Co 1"},
			{RowIndex: 2, MB: "00000002", Naziv: "Co 2"},
			{RowIndex: 3, MB: "00000003", Naziv: "Co 3"},
			{RowIndex: 4, MB: "00000004", Naziv: "Co 4"},
			{RowIndex: 5, MB: "00000005", Naziv: "Co 5"},
		},
		Config: domain.JobConfig{
			Currency:           "EUR",
			SelectedYears:      []int{2024},
			SelectedCategories: []string{"Poslovni prihodi"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait until job reaches running state.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := env.store.GetJob(context.Background(), job.ID)
		if err == nil && cur.Status == domain.JobStatusRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Active running job cannot be deleted -> 409 Conflict
	delReq := httptest.NewRequest(http.MethodDelete, "http://localhost:8080/jobs/"+job.ID, nil)
	addAuthAndCSRF(t, delReq, env.sessions, "alice", "pw", "alice@example.com")
	delRec := httptest.NewRecorder()
	env.router.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusConflict {
		t.Fatalf("DELETE active job = %d, want 409", delRec.Code)
	}

	// Pause live job -> 200 and controls show Resume
	pauseReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/jobs/"+job.ID+"/pause", nil)
	addAuthAndCSRF(t, pauseReq, env.sessions, "alice", "pw", "alice@example.com")
	pauseReq.Header.Set("HX-Request", "true")
	pauseReq.Header.Set("HX-Target", "job-controls")
	pauseRec := httptest.NewRecorder()
	env.router.ServeHTTP(pauseRec, pauseReq)
	if pauseRec.Code != http.StatusOK || !strings.Contains(pauseRec.Body.String(), "Resume") {
		t.Fatalf("POST pause = %d body=%s", pauseRec.Code, pauseRec.Body.String())
	}

	// Resume paused job -> 200 and controls show Pause
	resumeReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/jobs/"+job.ID+"/resume", nil)
	addAuthAndCSRF(t, resumeReq, env.sessions, "alice", "pw", "alice@example.com")
	resumeReq.Header.Set("HX-Request", "true")
	resumeReq.Header.Set("HX-Target", "job-controls")
	resumeRec := httptest.NewRecorder()
	env.router.ServeHTTP(resumeRec, resumeReq)
	if resumeRec.Code != http.StatusOK || !strings.Contains(resumeRec.Body.String(), "Pause") {
		t.Fatalf("POST resume = %d body=%s", resumeRec.Code, resumeRec.Body.String())
	}

	// Cancel running job -> 200, then WaitJob completes with cancelled status
	cancelReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/jobs/"+job.ID+"/cancel", nil)
	addAuthAndCSRF(t, cancelReq, env.sessions, "alice", "pw", "alice@example.com")
	cancelReq.Header.Set("HX-Request", "true")
	cancelRec := httptest.NewRecorder()
	env.router.ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("POST cancel = %d", cancelRec.Code)
	}

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer waitCancel()
	if err := env.manager.WaitJob(waitCtx, job.ID); err != nil {
		t.Fatal(err)
	}
	cancelled, err := env.store.GetJob(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != domain.JobStatusCancelled {
		t.Fatalf("cancelled job status = %s, want cancelled", cancelled.Status)
	}
}

func TestShortJobIDRenderingNoPanic(t *testing.T) {
	env := newFullWebTestEnv(t, nil)

	shortJob := &domain.Job{
		ID:                 "abc",
		OwnerUsername:      "alice",
		Status:             domain.JobStatusRunning,
		Currency:           "EUR",
		SelectedYears:      []int{2024},
		SelectedCategories: []string{"Poslovni prihodi"},
		TotalRows:          1,
		UniqueCompanies:    1,
	}
	if err := env.store.CreateJob(context.Background(), shortJob); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/", "/history", "/jobs/abc"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		addAuthAndCSRF(t, req, env.sessions, "alice", "pw", "alice@example.com")
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s with short job ID = %d", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "abc") {
			t.Fatalf("GET %s response did not contain short job ID abc", path)
		}
	}
}

func TestOptionalEmailLoginAndJobSubmission(t *testing.T) {
	env := newFullWebTestEnv(t, nil)

	// Login page must not render an email field.
	loginReq := httptest.NewRequest(http.MethodGet, "/login", nil)
	loginRec := httptest.NewRecorder()
	env.router.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("GET /login = %d", loginRec.Code)
	}
	if strings.Contains(loginRec.Body.String(), `name="email"`) {
		t.Fatalf("GET /login should not render email input")
	}

	// Stage a paste upload so we can test job submission with and without email.
	pasteForm := url.Values{
		"paste_data": {"MB,Naziv\n17123456,Alpha\n"},
	}
	pasteReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/workspace/paste", strings.NewReader(pasteForm.Encode()))
	addAuthAndCSRF(t, pasteReq, env.sessions, "alice", "pw", "")
	pasteReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pasteRec := httptest.NewRecorder()
	env.router.ServeHTTP(pasteRec, pasteReq)
	if pasteRec.Code != http.StatusOK {
		t.Fatalf("POST /workspace/paste = %d: %s", pasteRec.Code, pasteRec.Body.String())
	}
	uploadID := extractRegex(t, pasteRec.Body.String(), `name="upload_id" value="([^"]+)"`)
	if uploadID == "" {
		t.Fatalf("missing upload_id in paste response")
	}

	// Enabling email notifications without any recipients must fail validation (422).
	missingEmailForm := url.Values{
		"upload_id":        {uploadID},
		"mb_column":        {"MB"},
		"naziv_column":     {"Naziv"},
		"currency":         {"EUR"},
		"years":            {"2024"},
		"categories":       {"Poslovni prihodi"},
		"email_enabled":    {"true"},
		"email_recipients": {""},
	}
	badReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/jobs", strings.NewReader(missingEmailForm.Encode()))
	addAuthAndCSRF(t, badReq, env.sessions, "alice", "pw", "")
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badRec := httptest.NewRecorder()
	env.router.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /jobs with email_enabled=true and empty recipients = %d, want 422", badRec.Code)
	}

	// Submitting without email_enabled must succeed with no email addresses.
	noEmailForm := url.Values{
		"upload_id":     {uploadID},
		"mb_column":     {"MB"},
		"naziv_column":  {"Naziv"},
		"currency":      {"EUR"},
		"years":         {"2024"},
		"categories":    {"Poslovni prihodi"},
		"email_enabled": {"false"},
	}
	okReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/jobs", strings.NewReader(noEmailForm.Encode()))
	addAuthAndCSRF(t, okReq, env.sessions, "alice", "pw", "")
	okReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	okReq.Header.Set("HX-Request", "true")
	okRec := httptest.NewRecorder()
	env.router.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("POST /jobs without email = %d: %s", okRec.Code, okRec.Body.String())
	}
	jobID := strings.TrimPrefix(okRec.Header().Get("HX-Redirect"), "/jobs/")
	if jobID == "" {
		t.Fatalf("missing HX-Redirect job ID: %q", okRec.Header().Get("HX-Redirect"))
	}

	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := env.manager.WaitJob(waitCtx, jobID); err != nil {
		t.Fatalf("WaitJob(%s): %v", jobID, err)
	}

	job, err := env.store.GetJob(context.Background(), jobID)
	if err != nil {
		t.Fatalf("GetJob(%s): %v", jobID, err)
	}
	if job.EmailSettings.Enabled || len(job.DeliveryEmails) != 0 {
		t.Fatalf("expected no email delivery on job, got enabled=%v delivery=%v", job.EmailSettings.Enabled, job.DeliveryEmails)
	}
}

func TestSMTPUnavailableDisablesEmailOptionAndRejectsEmailJobs(t *testing.T) {
	cases := []struct {
		name           string
		checker        SMTPChecker
		wantChip       string
		wantDisabled   bool
		wantSubmitCode int
	}{
		{
			name:           "unconfigured",
			checker:        nil,
			wantChip:       "SMTP unconfigured",
			wantDisabled:   true,
			wantSubmitCode: http.StatusUnprocessableEntity,
		},
		{
			name: "verification_failed",
			checker: stubSMTPChecker{
				status: email.SMTPStatus{
					Configured: true,
					Verified:   false,
					Ready:      false,
					Reason:     "SMTP server connection or authentication failed",
				},
			},
			wantChip:       "SMTP check failed",
			wantDisabled:   true,
			wantSubmitCode: http.StatusUnprocessableEntity,
		},
		{
			name: "verified_ready",
			checker: stubSMTPChecker{
				status: email.SMTPStatus{
					Configured: true,
					Verified:   true,
					Ready:      true,
				},
			},
			wantChip:       "",
			wantDisabled:   false,
			wantSubmitCode: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newFullWebTestEnvWithSMTP(t, nil, tc.checker)

			pasteForm := url.Values{"paste_data": {"MB,Naziv\n17123456,Alpha\n"}}
			pasteReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/workspace/paste", strings.NewReader(pasteForm.Encode()))
			addAuthAndCSRF(t, pasteReq, env.sessions, "alice", "pw", "")
			pasteReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			pasteRec := httptest.NewRecorder()
			env.router.ServeHTTP(pasteRec, pasteReq)
			if pasteRec.Code != http.StatusOK {
				t.Fatalf("POST /workspace/paste = %d: %s", pasteRec.Code, pasteRec.Body.String())
			}

			body := pasteRec.Body.String()
			if tc.wantDisabled {
				if !strings.Contains(body, `toggle-row is-disabled`) {
					t.Fatalf("expected disabled toggle-row class in configure HTML")
				}
				if !strings.Contains(body, `x-model="emailEnabled" disabled`) {
					t.Fatalf("expected disabled attribute on emailEnabled checkbox")
				}
				if tc.wantChip != "" && !strings.Contains(body, tc.wantChip) {
					t.Fatalf("expected chip %q in configure HTML", tc.wantChip)
				}
				if !strings.Contains(body, `"smtp_configured":false`) {
					t.Fatalf("expected smtp_configured=false in configure init data")
				}
			} else {
				if strings.Contains(body, `toggle-row is-disabled`) {
					t.Fatalf("did not expect disabled toggle-row class when SMTP is ready")
				}
				if strings.Contains(body, `x-model="emailEnabled" disabled`) {
					t.Fatalf("did not expect disabled attribute when SMTP is ready")
				}
				if !strings.Contains(body, `"smtp_configured":true`) {
					t.Fatalf("expected smtp_configured=true in configure init data")
				}
			}

			uploadID := extractRegex(t, body, `name="upload_id" value="([^"]+)"`)
			if uploadID == "" {
				t.Fatalf("missing upload_id")
			}

			jobForm := url.Values{
				"upload_id":        {uploadID},
				"mb_column":        {"MB"},
				"naziv_column":     {"Naziv"},
				"currency":         {"EUR"},
				"years":            {"2024"},
				"categories":       {"Poslovni prihodi"},
				"email_enabled":    {"true"},
				"email_recipients": {"alice@example.com"},
			}
			submitReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/jobs", strings.NewReader(jobForm.Encode()))
			addAuthAndCSRF(t, submitReq, env.sessions, "alice", "pw", "")
			submitReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			submitReq.Header.Set("HX-Request", "true")
			submitRec := httptest.NewRecorder()
			env.router.ServeHTTP(submitRec, submitReq)
			if submitRec.Code != tc.wantSubmitCode {
				t.Fatalf("POST /jobs = %d, want %d: %s", submitRec.Code, tc.wantSubmitCode, submitRec.Body.String())
			}
		})
	}
}

func extractRegex(t *testing.T, input, pattern string) string {
	t.Helper()
	re := regexp.MustCompile(pattern)
	m := re.FindStringSubmatch(input)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

func ptrFloat(v float64) *float64 {
	return &v
}
