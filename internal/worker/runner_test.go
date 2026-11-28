package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/email"
	"github.com/dusaan-m/scoring-scraper/internal/scraper"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/xuri/excelize/v2"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "worker-test.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close test store: %v", err)
		}
	})
	return s
}

func TestRunnerEndToEndWithMockScoringAndSMTP(t *testing.T) {
	mockScoring := newMockScoringHTTP(t, "alice", "secret-pass-e2e")
	mockSMTP := newLoopbackSMTP(t)
	s := openTestStore(t)
	dataDir := t.TempDir()

	mailer := email.NewMailer(email.SMTPConfig{
		Host:    mockSMTP.host,
		Port:    mockSMTP.port,
		User:    "mailer",
		Pass:    "mailer-pass",
		From:    "noreply@example.com",
		TLS:     false,
		BaseURL: "https://scoring.milivojevic.tech",
		Timeout: 5 * time.Second,
	})

	mgr, err := NewManager(ManagerConfig{
		Store:            s,
		Notifier:         mailer,
		ScoringBaseURL:   mockScoring.server.URL,
		DataDir:          dataDir,
		WorkersPerJob:    2,
		MaxGlobalWorkers: 4,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	job, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername:   "Alice",
		Credentials:     Credentials{Username: "alice", Password: "secret-pass-e2e"},
		SourceFilename:  "portfolio.csv",
		SourceType:      "csv",
		OriginalHeaders: []string{"MB", "Naziv", "PIB"},
		Companies: []domain.CompanyInput{
			{RowIndex: 1, MB: "00006666", Naziv: "Alpha d.o.o.", PrimaryIdentifier: "00006666", IdentifierType: "mb", OriginalRow: map[string]string{"MB": "00006666", "Naziv": "Alpha d.o.o.", "PIB": "100111222"}},
			{RowIndex: 2, MB: "17162543", Naziv: "Telekom Srbija", PrimaryIdentifier: "17162543", IdentifierType: "mb", OriginalRow: map[string]string{"MB": "17162543", "Naziv": "Telekom Srbija", "PIB": "100002887"}},
			// Duplicate MB 00006666 with distinct OriginalRow must not be scraped twice.
			{RowIndex: 3, MB: "00006666", Naziv: "Alpha Duplicate Row", PrimaryIdentifier: "00006666", IdentifierType: "mb", OriginalRow: map[string]string{"MB": "00006666", "Naziv": "Alpha Duplicate Row", "PIB": "100111999"}},
			{RowIndex: 4, MB: "00090001", Naziv: "Empty Co", PrimaryIdentifier: "00090001", IdentifierType: "mb", OriginalRow: map[string]string{"MB": "00090001", "Naziv": "Empty Co", "PIB": "90001"}},
		},
		Config: domain.JobConfig{
			Currency:           domain.CurrencyEUR,
			SelectedYears:      []int{2024, 2023},
			SelectedCategories: []string{"Poslovni prihodi", "EBITDA", "Neto dug / EBITDA", "Ownership"},
			EnrichOriginal:     true,
			IncludeDerived:     true,
			EmailSettings: domain.EmailSettings{
				Enabled:    true,
				OnSuccess:  true,
				Recipients: []string{"analyst@example.com"},
			},
		},
	})
	if err != nil {
		t.Fatalf("SubmitJob: %v", err)
	}

	waitCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := mgr.WaitJob(waitCtx, job.ID); err != nil {
		t.Fatalf("WaitJob: %v", err)
	}

	if mgr.HasCredentials(job.ID) {
		t.Fatalf("expected credentials to be wiped after completion")
	}

	// Duplicate MB 00006666 must only trigger 1 search call.
	if got := mockScoring.searchCallsFor("00006666"); got != 1 {
		t.Fatalf("search calls for duplicate MB 00006666 = %d, want 1", got)
	}

	finalJob, err := s.GetJob(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if finalJob.Status != domain.JobStatusCompleted {
		t.Fatalf("Status = %s (err=%q), want completed", finalJob.Status, finalJob.ErrorMessage)
	}
	if finalJob.TotalRows != 4 || finalJob.UniqueCompanies != 3 ||
		finalJob.ProcessedCount != 4 || finalJob.SuccessCount != 3 ||
		finalJob.NoDataCount != 1 || finalJob.FailedCount != 0 {
		t.Fatalf("unexpected job counts: %+v", finalJob)
	}
	if finalJob.ResultXlsxPath == "" {
		t.Fatalf("ResultXlsxPath is empty")
	}

	items, err := s.GetJobItems(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("GetJobItems: %v", err)
	}
	if len(items) != 4 {
		t.Fatalf("items len = %d, want 4", len(items))
	}
	if items[0].Status != domain.JobItemStatusSuccess || items[2].Status != domain.JobItemStatusSuccess {
		t.Fatalf("duplicate MB items status = (%s, %s), want success", items[0].Status, items[2].Status)
	}
	if items[3].Status != domain.JobItemStatusNoData {
		t.Fatalf("no_data company status = %s, want no_data", items[3].Status)
	}

	// Reopen generated workbook and inspect typed cells, preserved MB zeros, enrich column, ownership, and summary.
	wb, err := excelize.OpenFile(finalJob.ResultXlsxPath)
	if err != nil {
		t.Fatalf("open generated workbook %q: %v", finalJob.ResultXlsxPath, err)
	}
	defer func() { _ = wb.Close() }()

	if val, err := wb.GetCellValue("Summary & Errors", "B15"); err != nil || val != "3" {
		t.Fatalf("Summary Succeeded = (%q, %v), want 3", val, err)
	}
	if val, err := wb.GetCellValue("Summary & Errors", "B16"); err != nil || val != "1" {
		t.Fatalf("Summary No Financial Data = (%q, %v), want 1", val, err)
	}
	if val, err := wb.GetCellValue("2024", "A2"); err != nil || val != "00006666" {
		t.Fatalf("2024 A2 MB = (%q, %v), want 00006666", val, err)
	}
	if ct, err := wb.GetCellType("2024", "A2"); err != nil || ct != excelize.CellTypeSharedString {
		t.Fatalf("2024 A2 MB CellType = (%v, %v), want CellTypeSharedString", ct, err)
	}
	if val, err := wb.GetCellValue("2024", "C2"); err != nil || val != "100111222" {
		t.Fatalf("2024 C2 enriched PIB = (%q, %v), want 100111222", val, err)
	}
	if val, err := wb.GetCellValue("2024", "C4"); err != nil || val != "100111999" {
		t.Fatalf("2024 C4 enriched PIB for duplicate row = (%q, %v), want 100111999", val, err)
	}
	if ct, err := wb.GetCellType("2024", "D2"); err != nil || (ct != excelize.CellTypeUnset && ct != excelize.CellTypeNumber) {
		t.Fatalf("2024 D2 Poslovni prihodi CellType = (%v, %v), want native numeric cell", ct, err)
	}
	if rawVal, err := wb.GetCellValue("2024", "D2", excelize.Options{RawCellValue: true}); err != nil || rawVal != "125000" {
		t.Fatalf("2024 D2 raw value = (%q, %v), want 125000", rawVal, err)
	}
	if rawVal, err := wb.GetCellValue("2024", "F2", excelize.Options{RawCellValue: true}); err != nil || rawVal != "1.45" {
		t.Fatalf("2024 F2 Neto dug / EBITDA raw value = (%q, %v), want 1.45", rawVal, err)
	}
	if val, err := wb.GetCellValue("2024", "G2"); err != nil || !strings.Contains(val, "Marko Markovic (60.0%)") {
		t.Fatalf("2024 G2 Ownership = (%q, %v)", val, err)
	}

	// Verify email was sent with the generated workbook bytes attached.
	rawXLSX, err := os.ReadFile(finalJob.ResultXlsxPath)
	if err != nil {
		t.Fatalf("read exported xlsx: %v", err)
	}
	msgs := mockSMTP.messages()
	if len(msgs) != 1 {
		t.Fatalf("SMTP message count = %d, want 1", len(msgs))
	}
	encodedXLSX := base64.StdEncoding.EncodeToString(rawXLSX)
	normalizedRaw := strings.ReplaceAll(strings.ReplaceAll(string(msgs[0].raw), "\r", ""), "\n", "")
	if !strings.Contains(normalizedRaw, encodedXLSX) {
		t.Fatalf("captured SMTP email did not contain matching xlsx attachment payload")
	}
}

func TestRunnerCacheHitsPartialReuseTTLsAndForceFresh(t *testing.T) {
	s := openTestStore(t)
	dataDir := t.TempDir()

	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	var loginCalls atomic.Int32
	var scrapeRequestsMu sync.Mutex
	var recordedRequests []scraper.ScrapeRequest

	fakeClient := &stubScraperClient{
		loginFn: func(ctx context.Context) error {
			loginCalls.Add(1)
			return nil
		},
		scrapeFn: func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
			scrapeRequestsMu.Lock()
			recordedRequests = append(recordedRequests, req)
			scrapeRequestsMu.Unlock()

			res := &scraper.ScrapeResult{
				Search: scraper.SearchResult{
					CompanyURL:   "http://www.scoring.rs/Firma/TEST_100",
					InternalID:   "100",
					ResolvedName: "Test Co",
					MB:           req.Query,
				},
				Currency: req.Currency,
			}
			if req.FetchSkraceni {
				res.Skraceni = domain.FinancialTable{
					"Poslovni prihodi": {2024: {Raw: "1.000,00", Numeric: ptrFloat(1000)}},
				}
			}
			if req.FetchKompletni {
				res.Kompletni = domain.FinancialTable{
					"Neto dug / EBITDA": {2024: {Raw: "2,50", Numeric: ptrFloat(2.5)}},
				}
			}
			if req.FetchNetwork {
				res.Network = &domain.NetworkData{
					Owners: []domain.Owner{{Name: "Owner One", EntityType: "Person", Percent: ptrFloat(100), RawPercent: "100%"}},
				}
			}
			return res, nil
		},
	}

	mgr, err := NewManager(ManagerConfig{
		Store:              s,
		ClientFactory:      func(username, password string) (ScraperClient, error) { return fakeClient, nil },
		DataDir:            dataDir,
		WorkersPerJob:      1,
		MaxGlobalWorkers:   2,
		FinancialsCacheTTL: 24 * time.Hour,
		OwnershipCacheTTL:  2 * time.Hour,
		Now:                clock,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// 1. Seed cache with Skraceni + Network only (no Kompletni).
	finAt := now.Add(-1 * time.Hour)
	ownAt := now.Add(-1 * time.Hour)
	skraceniSeed, _ := json.Marshal(domain.FinancialTable{
		"Poslovni prihodi": {2024: {Raw: "500,00", Numeric: ptrFloat(500)}},
	})
	networkSeed, _ := json.Marshal(domain.NetworkData{
		Owners: []domain.Owner{{Name: "Cached Owner", EntityType: "Person", Percent: ptrFloat(50), RawPercent: "50%"}},
	})
	if err := s.UpsertCachedCompany(context.Background(), &domain.CachedCompany{
		MB:                  "11112222",
		Currency:            domain.CurrencyEUR,
		InternalID:          "100",
		CompanyURL:          "http://www.scoring.rs/Firma/CACHED_100",
		ResolvedName:        "Cached Co",
		SkraceniJSON:        string(skraceniSeed),
		NetworkJSON:         string(networkSeed),
		FinancialsFetchedAt: &finAt,
		OwnershipFetchedAt:  &ownAt,
		UpdatedAt:           now,
	}); err != nil {
		t.Fatalf("UpsertCachedCompany: %v", err)
	}

	// Job A: requests Skraceni + Network (both fresh in cache) -> 0 Login & 0 ScrapeCompany calls!
	jobA, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies:     []domain.CompanyInput{{RowIndex: 1, MB: "11112222", Naziv: "Cached Co"}},
		Config: domain.JobConfig{
			Currency:           domain.CurrencyEUR,
			SelectedYears:      []int{2024},
			SelectedCategories: []string{"Poslovni prihodi", "Ownership"},
		},
	})
	if err != nil {
		t.Fatalf("SubmitJob A: %v", err)
	}
	if err := mgr.WaitJob(context.Background(), jobA.ID); err != nil {
		t.Fatalf("WaitJob A: %v", err)
	}
	gotA, _ := s.GetJob(context.Background(), jobA.ID)
	if gotA.CacheHitCount != 1 || loginCalls.Load() != 0 || len(recordedRequests) != 0 {
		t.Fatalf("full cache hit expected 0 scoring calls, got logins=%d reqs=%d cacheHits=%d",
			loginCalls.Load(), len(recordedRequests), gotA.CacheHitCount)
	}

	// Job B: requests Skraceni (cached) + Kompletni (missing) -> must fetch ONLY Kompletni and merge!
	jobB, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies:     []domain.CompanyInput{{RowIndex: 1, MB: "11112222", Naziv: "Cached Co"}},
		Config: domain.JobConfig{
			Currency:           domain.CurrencyEUR,
			SelectedYears:      []int{2024},
			SelectedCategories: []string{"Poslovni prihodi", "Neto dug / EBITDA"},
		},
	})
	if err != nil {
		t.Fatalf("SubmitJob B: %v", err)
	}
	if err := mgr.WaitJob(context.Background(), jobB.ID); err != nil {
		t.Fatalf("WaitJob B: %v", err)
	}
	scrapeRequestsMu.Lock()
	reqB := recordedRequests[0]
	recordedRequests = nil
	scrapeRequestsMu.Unlock()
	if reqB.FetchSkraceni || !reqB.FetchKompletni || reqB.FetchNetwork {
		t.Fatalf("partial cache reuse fetched wrong sources: %+v", reqB)
	}
	itemsB, _ := s.GetJobItems(context.Background(), jobB.ID)
	var mergedB domain.FinancialTable
	if err := json.Unmarshal([]byte(itemsB[0].FinancialsJSON), &mergedB); err != nil {
		t.Fatalf("unmarshal merged financials: %v", err)
	}
	if mergedB["Poslovni prihodi"][2024].Raw != "500,00" || mergedB["Neto dug / EBITDA"][2024].Raw != "2,50" {
		t.Fatalf("merged financials missing cached+live values: %+v", mergedB)
	}

	// Job C: advance clock by 3 hours -> Ownership (2h TTL) expired, Financials (24h TTL) still fresh -> fetches ONLY Network!
	now = now.Add(3 * time.Hour)
	jobC, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies:     []domain.CompanyInput{{RowIndex: 1, MB: "11112222", Naziv: "Cached Co"}},
		Config: domain.JobConfig{
			Currency:           domain.CurrencyEUR,
			SelectedYears:      []int{2024},
			SelectedCategories: []string{"Poslovni prihodi", "Ownership"},
		},
	})
	if err != nil {
		t.Fatalf("SubmitJob C: %v", err)
	}
	if err := mgr.WaitJob(context.Background(), jobC.ID); err != nil {
		t.Fatalf("WaitJob C: %v", err)
	}
	scrapeRequestsMu.Lock()
	reqC := recordedRequests[0]
	recordedRequests = nil
	scrapeRequestsMu.Unlock()
	if reqC.FetchSkraceni || reqC.FetchKompletni || !reqC.FetchNetwork {
		t.Fatalf("expired ownership TTL fetched wrong sources: %+v", reqC)
	}

	// Job D: ForceFresh=true bypasses fresh cache completely.
	jobD, err := mgr.SubmitJob(context.Background(), SubmitJobRequest{
		OwnerUsername: "alice",
		Credentials:   Credentials{Username: "alice", Password: "pw"},
		Companies:     []domain.CompanyInput{{RowIndex: 1, MB: "11112222", Naziv: "Cached Co"}},
		Config: domain.JobConfig{
			Currency:           domain.CurrencyEUR,
			SelectedYears:      []int{2024},
			SelectedCategories: []string{"Poslovni prihodi", "Ownership"},
			ForceFresh:         true,
		},
	})
	if err != nil {
		t.Fatalf("SubmitJob D: %v", err)
	}
	if err := mgr.WaitJob(context.Background(), jobD.ID); err != nil {
		t.Fatalf("WaitJob D: %v", err)
	}
	scrapeRequestsMu.Lock()
	reqD := recordedRequests[0]
	scrapeRequestsMu.Unlock()
	if !reqD.FetchSkraceni || reqD.FetchKompletni || !reqD.FetchNetwork {
		t.Fatalf("ForceFresh fetched wrong sources: %+v", reqD)
	}
	gotD, _ := s.GetJob(context.Background(), jobD.ID)
	if gotD.CacheHitCount != 0 {
		t.Fatalf("ForceFresh CacheHitCount = %d, want 0", gotD.CacheHitCount)
	}
}

type stubScraperClient struct {
	loginFn  func(ctx context.Context) error
	scrapeFn func(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error)
}

func (c *stubScraperClient) Login(ctx context.Context) error {
	if c.loginFn != nil {
		return c.loginFn(ctx)
	}
	return nil
}

func (c *stubScraperClient) ScrapeCompany(ctx context.Context, req scraper.ScrapeRequest) (*scraper.ScrapeResult, error) {
	if c.scrapeFn != nil {
		return c.scrapeFn(ctx, req)
	}
	return &scraper.ScrapeResult{}, nil
}

func ptrFloat(v float64) *float64 {
	return &v
}

type mockScoringHTTP struct {
	server   *httptest.Server
	username string
	password string

	mu          sync.Mutex
	authToken   string
	searchCalls map[string]int
}

func newMockScoringHTTP(t *testing.T, username, password string) *mockScoringHTTP {
	t.Helper()
	m := &mockScoringHTTP{
		username:    username,
		password:    password,
		searchCalls: make(map[string]int),
	}
	m.server = httptest.NewServer(http.HandlerFunc(m.serveHTTP))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockScoringHTTP) searchCallsFor(query string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.searchCalls[query]
}

func (m *mockScoringHTTP) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/Pristup/UlogujSe" {
		if r.Method == http.MethodGet {
			http.SetCookie(w, &http.Cookie{Name: "init", Value: "1", Path: "/"})
			_, _ = fmt.Fprint(w, `<form action="/Pristup/UlogujSe"></form>`)
			return
		}
		_ = r.ParseForm()
		if r.Form.Get("UserName") != m.username || r.Form.Get("Password") != m.password {
			_, _ = fmt.Fprint(w, `<div>Logovanje je bilo neuspešno</div>`)
			return
		}
		m.mu.Lock()
		m.authToken = "tok-1"
		m.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "auth", Value: "tok-1", Path: "/"})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if r.URL.Path == "/" {
		_, _ = fmt.Fprintf(w, `<html><span>%s</span><a>kraj rada</a></html>`, m.username)
		return
	}

	c, err := r.Cookie("auth")
	m.mu.Lock()
	tok := m.authToken
	m.mu.Unlock()
	if err != nil || c.Value != tok || tok == "" {
		http.Redirect(w, r, "/Pristup/UlogujSe", http.StatusFound)
		return
	}

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/Korisnik/PretragaAjax":
		_ = r.ParseForm()
		query := strings.TrimSpace(r.Form.Get("query"))
		m.mu.Lock()
		m.searchCalls[query]++
		m.mu.Unlock()
		switch query {
		case "00006666":
			_, _ = fmt.Fprint(w, `<table><tbody><tr><td><a href="/Firma/ALPHA_6666">ALPHA DOO</a></td></tr><tr class="data-row"><td>00006666</td><td>100111222</td></tr></tbody></table>`)
		case "17162543":
			_, _ = fmt.Fprint(w, `<table><tbody><tr><td><a href="/Firma/TELEKOM_84976">TELEKOM SRBIJA</a></td></tr><tr class="data-row"><td>17162543</td><td>100002887</td></tr></tbody></table>`)
		case "00090001":
			_, _ = fmt.Fprint(w, `<table><tbody><tr><td><a href="/Firma/EMPTY_90001">EMPTY CO</a></td></tr><tr class="data-row"><td>00090001</td><td>90001</td></tr></tbody></table>`)
		default:
			_, _ = fmt.Fprint(w, `<table><tbody></tbody></table>`)
		}
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/Firma/FinansijskiPodaci/skraceni/"):
		if strings.Contains(r.URL.Path, "90001") {
			_, _ = fmt.Fprint(w, "empty\n")
			return
		}
		_, _ = fmt.Fprint(w, strings.Join([]string{
			"Kompanija;;;",
			"Valuta;EUR;;",
			"Info;;;",
			"Pokazatelj;2023;2024;",
			"Poslovni prihodi;100.000,00;125.000,00;",
			"EBITDA;20.000,00;25.000,00;",
		}, "\r\n"))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/Firma/FinansijskiPodaciKompletni2021/"):
		if strings.Contains(r.URL.Path, "90001") {
			_, _ = fmt.Fprint(w, "empty\n")
			return
		}
		_, _ = fmt.Fprint(w, strings.Join([]string{
			"Kompanija;;;",
			"Valuta;EUR;;",
			"Info;;;",
			"Pokazatelj;2023;2024;",
			"Neto dug / EBITDA;1,80;1,45;",
		}, "\r\n"))
	case r.Method == http.MethodGet && r.URL.Path == "/Firma/PodaciZaPaukovuMrezuFirme":
		_, _ = fmt.Fprint(w, `{"vlasnici":[{"VlasnikOsoba":{"Ime":"Marko Markovic"},"Procenat":60},{"PravnoLice":"Alpha d.o.o.","Procenat":40}],"menadzment":[{"Ime":"Petar Petrovic","FirmaFunkcija":"Direktor"}],"cerke":[],"sestre":[]}`)
	default:
		http.NotFound(w, r)
	}
}

type smtpCaptured struct {
	raw []byte
}

type loopbackSMTP struct {
	ln   net.Listener
	host string
	port int

	mu   sync.Mutex
	msgs []smtpCaptured
}

func newLoopbackSMTP(t *testing.T) *loopbackSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen SMTP: %v", err)
	}
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse SMTP port: %v", err)
	}
	s := &loopbackSMTP{ln: ln, host: host, port: port}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				s.serveConn(c)
			}(conn)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	return s
}

func (s *loopbackSMTP) messages() []smtpCaptured {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]smtpCaptured(nil), s.msgs...)
}

func (s *loopbackSMTP) serveConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(conn)
	writeLine := func(line string) {
		_, _ = io.WriteString(conn, line+"\r\n")
	}
	writeLine("220 mock READY")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(trimmed)
		switch {
		case strings.HasPrefix(upper, "EHLO"):
			writeLine("250-mock")
			writeLine("250 AUTH PLAIN")
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			writeLine("235 OK")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			writeLine("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			writeLine("250 OK")
		case upper == "DATA":
			writeLine("354 GO")
			var buf bytes.Buffer
			for {
				dl, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				tline := strings.TrimRight(dl, "\r\n")
				if tline == "." {
					break
				}
				if strings.HasPrefix(tline, "..") {
					tline = tline[1:]
				}
				buf.WriteString(tline)
				buf.WriteString("\r\n")
			}
			s.mu.Lock()
			s.msgs = append(s.msgs, smtpCaptured{raw: buf.Bytes()})
			s.mu.Unlock()
			writeLine("250 OK")
		case upper == "RSET", upper == "NOOP":
			writeLine("250 OK")
		case upper == "QUIT":
			writeLine("221 BYE")
			return
		default:
			writeLine("250 OK")
		}
	}
}
