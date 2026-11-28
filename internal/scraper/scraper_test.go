package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

const (
	mockScoringUsername = "testuser"
	mockScoringPassword = "testpass"
	telekomSlug         = "TELEKOM%20SRBIJA_84976"
	noDataSlug          = "KOMPANIJA%20BEZ%20PODATAKA_90001"
)

type mockRateLimit struct {
	remaining  int
	retryAfter string
}

type mockScoringServer struct {
	server     *httptest.Server
	username   string
	password   string
	currency   string
	mu         sync.Mutex
	authToken  string
	tokenSeq   uint64
	hits       map[string]int
	rateLimits map[string]mockRateLimit
	loginCount atomic.Int32
}

func newMockScoringServer(t *testing.T) *mockScoringServer {
	t.Helper()
	mock := &mockScoringServer{
		username:   mockScoringUsername,
		password:   mockScoringPassword,
		currency:   "978",
		hits:       make(map[string]int),
		rateLimits: make(map[string]mockRateLimit),
	}
	mock.server = httptest.NewServer(http.HandlerFunc(mock.serveHTTP))
	t.Cleanup(mock.server.Close)
	return mock
}

func (m *mockScoringServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	m.recordHit(r.URL.EscapedPath())

	if r.URL.Path == "/Pristup/UlogujSe" {
		m.serveLogin(w, r)
		return
	}
	if r.URL.Path == "/" && r.Method == http.MethodGet {
		_, _ = fmt.Fprintf(w, `<html><span>%s</span><a>kraj rada</a></html>`, m.username)
		return
	}

	if !m.hasValidSession(r) {
		http.Redirect(w, r, "/Pristup/UlogujSe", http.StatusFound)
		return
	}
	if retryAfter, limited := m.consumeRateLimit(r.URL.EscapedPath()); limited {
		w.Header().Set("Retry-After", retryAfter)
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/Korisnik/PretragaAjax":
		m.serveSearch(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/Firma/FinansijskiPodaci/skraceni/"):
		m.serveFinancials(w, r, false)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/Firma/FinansijskiPodaciKompletni2021/"):
		m.serveFinancials(w, r, true)
	case r.Method == http.MethodGet && r.URL.Path == "/Firma/PodaciZaPaukovuMrezuFirme":
		m.serveNetwork(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (m *mockScoringServer) serveLogin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		http.SetCookie(w, &http.Cookie{Name: "initial", Value: "initialized", Path: "/"})
		_, _ = fmt.Fprint(w, `<form action="/Pristup/UlogujSe"><input name="UserName"><input name="Password"></form>`)
	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid login form", http.StatusBadRequest)
			return
		}
		initial, cookieErr := r.Cookie("initial")
		if cookieErr != nil || initial.Value != "initialized" ||
			r.Form.Get("UserName") != m.username || r.Form.Get("Password") != m.password ||
			r.Form.Get("RememberMe") != "false" {
			_, _ = fmt.Fprint(w, `<div>Logovanje je bilo neuspešno</div>`)
			return
		}

		m.mu.Lock()
		m.tokenSeq++
		token := fmt.Sprintf("session-%d", m.tokenSeq)
		m.authToken = token
		m.mu.Unlock()
		m.loginCount.Add(1)
		http.SetCookie(w, &http.Cookie{Name: "auth", Value: token, Path: "/", HttpOnly: true})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (m *mockScoringServer) serveSearch(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid search form", http.StatusBadRequest)
		return
	}
	query := strings.ToLower(strings.TrimSpace(r.Form.Get("query")))
	if query == "" || strings.Contains(query, "nepostojeca") {
		return
	}
	if r.Form.Get("page") != "1" || r.Form.Get("sort") != "0" || r.Form.Get("modal") != "false" {
		http.Error(w, "unexpected search form", http.StatusBadRequest)
		return
	}
	_, _ = fmt.Fprintf(w, `<tr><td><a href="/Firma/%s" title="Preduzeće za telekomunikacije Telekom Srbija">Telekom Srbija</a></td></tr>
<tr class="data-row"><td>17162543</td><td>100002887</td></tr>
<tr><td><a href="/Firma/%s" title="Kompanija bez finansijskih podataka">Kompanija bez finansijskih podataka</a></td></tr>
<tr class="data-row"><td>11111111</td><td>101010101</td></tr>`, telekomSlug, noDataSlug)
}

func (m *mockScoringServer) serveFinancials(w http.ResponseWriter, r *http.Request, complete bool) {
	if r.URL.Query().Get("format") != "csv1ep" {
		http.Error(w, "unexpected financial format", http.StatusBadRequest)
		return
	}
	currency := r.URL.Query().Get("sifraKursa")
	if !oneOf(currency, "941", "978", "840") || (m.currency != "" && currency != m.currency) {
		http.Error(w, "unexpected currency code", http.StatusBadRequest)
		return
	}
	path := r.URL.EscapedPath()
	if strings.HasSuffix(path, noDataSlug) {
		_, _ = fmt.Fprint(w, "KOMPANIJA BEZ PODATAKA\nMB: 11111111\nPIB: 101010101\n;2023;2024\n")
		return
	}
	if !strings.HasSuffix(path, telekomSlug) {
		http.NotFound(w, r)
		return
	}

	if complete {
		_, _ = fmt.Fprint(w, "TELEKOM SRBIJA\nMB: 17162543\nPIB: 100002887\n;2023;2024\n\"B. STALNA IMOVINA \r\n(0003 + 0009 + 0017)\";10;20\nVelicina;VELIKO;VELIKO\nZ Test;2,40;2,55\nNeto dug / EBITDA;0,23;0,18\n")
		return
	}
	_, _ = fmt.Fprint(w, "TELEKOM SRBIJA\nMB: 17162543\nPIB: 100002887\n;2023;2024\nPoslovni prihodi;1.432.403.342;1.500.000.000\nUkupna aktiva;2.000;2.500\nNeto dug / EBITDA;4,00;/\n")
}

func (m *mockScoringServer) serveNetwork(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id != "84976" && id != "90001" {
		http.Error(w, "unexpected company ID", http.StatusBadRequest)
		return
	}
	if r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
		http.Error(w, "missing AJAX request header", http.StatusBadRequest)
		return
	}
	slug := telekomSlug
	if id == "90001" {
		slug = noDataSlug
	}
	wantReferer := m.server.URL + "/Firma/" + slug
	if r.Referer() != wantReferer {
		http.Error(w, "unexpected company referer", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprint(w, `{
		"vlasnici": [
			{"PravnoLice":"Telekom Srbija a.d.","Procenat":58.11},
			{"VlasnikOsoba":{"Ime":"Ana Petrović"},"Procenat":12.5}
		],
		"menadzment": [
			{"Ime":"Milan Marković","ImeGodine":"Milan Marković (52)","FirmaFunkcija":"Generalni direktor"},
			{"Ime":"Jelena Jovanović","FirmaFunkcija":"Direktor"}
		],
		"cerke": [
			{"Naziv":"Telekom Srbija Global","NazivPun":"Telekom Srbija Global d.o.o.","Procenat":100}
		],
		"sestre": [
			{"Naziv":"Mtel","NazivPun":"Mtel a.d."}
		]
	}`)
}

func (m *mockScoringServer) hasValidSession(r *http.Request) bool {
	cookie, err := r.Cookie("auth")
	if err != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return cookie.Value != "" && cookie.Value == m.authToken
}

func (m *mockScoringServer) recordHit(path string) {
	m.mu.Lock()
	m.hits[path]++
	m.mu.Unlock()
}

func (m *mockScoringServer) HitCount(path string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hits[path]
}

func (m *mockScoringServer) ExpireSession() {
	m.mu.Lock()
	m.tokenSeq++
	m.authToken = fmt.Sprintf("expired-%d", m.tokenSeq)
	m.mu.Unlock()
}

func (m *mockScoringServer) LoginCount() int32 {
	return m.loginCount.Load()
}

func (m *mockScoringServer) FailFirstRequests(path string, count int, retryAfter string) {
	m.mu.Lock()
	m.rateLimits[path] = mockRateLimit{remaining: count, retryAfter: retryAfter}
	m.mu.Unlock()
}

func (m *mockScoringServer) consumeRateLimit(path string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	limit := m.rateLimits[path]
	if limit.remaining <= 0 {
		return "", false
	}
	limit.remaining--
	m.rateLimits[path] = limit
	return limit.retryAfter, true
}

func TestMockScoringEndToEndFlow(t *testing.T) {
	mock := newMockScoringServer(t)
	mock.currency = "941"
	client := newTestClient(t, mock.server.URL)
	if err := client.Login(context.Background()); err != nil {
		t.Fatal(err)
	}

	result, err := client.ScrapeCompany(context.Background(), ScrapeRequest{
		Query:    "17162543",
		Currency: domain.CurrencyRSD,
		Categories: []string{
			"Poslovni prihodi", "Neto dug / EBITDA", "Velicina", "Z Test",
			"Ownership", "Directors", "Related Entities",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Search.InternalID != "84976" || result.Search.MB != "17162543" {
		t.Fatalf("unexpected search result: %+v", result.Search)
	}
	if result.Currency != domain.CurrencyRSD || !result.HasFinancialData {
		t.Fatalf("currency/data status = %q/%v", result.Currency, result.HasFinancialData)
	}
	if got := result.Financials["Poslovni prihodi"][2023].Raw; got != "1.432.403.342" {
		t.Errorf("Poslovni prihodi = %q", got)
	}
	if got := result.Financials["Neto dug / EBITDA"][2023].Raw; got != "0,23" {
		t.Errorf("complete financial ratio did not override short data: %q", got)
	}
	if got := result.Financials["Neto dug / EBITDA"][2024].Raw; got != "0,18" {
		t.Errorf("complete financial ratio missing: %q", got)
	}
	if got := result.Financials["Velicina"][2024].Raw; got != "VELIKO" {
		t.Errorf("kompletni-exclusive Velicina = %q", got)
	}
	if got := result.Financials["Z Test"][2024].Raw; got != "2,55" {
		t.Errorf("kompletni-exclusive Z Test = %q", got)
	}
	if got := result.Financials["B. STALNA IMOVINA (0003 + 0009 + 0017)"][2023].Raw; got != "10" {
		t.Errorf("multiline complete label was not normalized: %q", got)
	}
	if result.Network == nil {
		t.Fatal("expected network data")
	}
	network := result.Network
	if len(network.Owners) != 2 || network.Owners[0].Name != "Telekom Srbija a.d." ||
		network.Owners[0].EntityType != EntityTypeCompany ||
		network.Owners[1].Name != "Ana Petrović" || network.Owners[1].EntityType != EntityTypePerson {
		t.Errorf("owners were not parsed from both schema variants: %+v", network.Owners)
	}
	if len(network.Directors) != 2 || network.Directors[0] != "Milan Marković (Generalni direktor)" {
		t.Errorf("directors = %v", network.Directors)
	}
	if len(network.RelatedEntities) != 2 ||
		network.RelatedEntities[0] != "Telekom Srbija Global (Subsidiary, 100%)" ||
		network.RelatedEntities[1] != "Mtel (Related)" {
		t.Errorf("subsidiaries and sisters = %v", network.RelatedEntities)
	}
	if !json.Valid(network.Raw) || !strings.Contains(string(network.Raw), `"VlasnikOsoba"`) {
		t.Errorf("raw network JSON was not preserved: %q", network.Raw)
	}
}

func TestMockScoringSkipsUnrequestedEndpoints(t *testing.T) {
	mock := newMockScoringServer(t)
	client := newTestClient(t, mock.server.URL)
	if err := client.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := client.ScrapeCompany(context.Background(), ScrapeRequest{
		Query:      "17162543",
		Categories: []string{"Poslovni prihodi"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := mock.HitCount("/Firma/FinansijskiPodaci/skraceni/" + telekomSlug); got != 1 {
		t.Errorf("skraceni endpoint hits = %d, want 1", got)
	}
	if got := mock.HitCount("/Firma/FinansijskiPodaciKompletni2021/" + telekomSlug); got != 0 {
		t.Errorf("kompletni2021 endpoint hits = %d, want 0", got)
	}
	if got := mock.HitCount("/Firma/PodaciZaPaukovuMrezuFirme"); got != 0 {
		t.Errorf("network endpoint hits = %d, want 0", got)
	}
}

func TestMockScoringLoginFailure(t *testing.T) {
	mock := newMockScoringServer(t)
	client, err := NewClient(mockScoringUsername, "wrong-password", ClientConfig{BaseURL: mock.server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Login(context.Background()); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("Login() error = %v, want ErrInvalidCredentials", err)
	}
}

func TestMockScoringMidScrapeSessionExpiryConcurrent(t *testing.T) {
	mock := newMockScoringServer(t)
	client := newTestClient(t, mock.server.URL)
	if err := client.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	initialLogins := mock.LoginCount()
	mock.ExpireSession()

	const workers = 4
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := client.ScrapeCompany(context.Background(), ScrapeRequest{
				Query:         "17162543",
				FetchSkraceni: true,
			})
			if err == nil && (!result.HasFinancialData || result.Search.InternalID != "84976") {
				err = fmt.Errorf("scrape returned incomplete result")
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if got := mock.LoginCount(); got != initialLogins+1 {
		t.Errorf("successful login count = %d, want exactly one re-login after %d", got, initialLogins)
	}
}

func TestMockScoringMissingFinancialDataWithOwnership(t *testing.T) {
	mock := newMockScoringServer(t)
	client := newTestClient(t, mock.server.URL)
	if err := client.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	result, err := client.ScrapeCompany(context.Background(), ScrapeRequest{
		Query:      "Kompanija bez finansijskih podataka",
		Categories: []string{"Poslovni prihodi", "Velicina", "Ownership", "Directors"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.HasFinancialData || len(result.Financials) != 0 {
		t.Errorf("expected empty financial data, got %+v", result.Financials)
	}
	if len(result.Warnings) != 2 ||
		result.Warnings[0] != "skraceni: no financial data" ||
		result.Warnings[1] != "kompletni2021: no financial data" {
		t.Errorf("warnings = %v", result.Warnings)
	}
	if result.Network == nil || len(result.Network.Owners) != 2 || len(result.Network.Directors) != 2 {
		t.Errorf("ownership/network data should remain available: %+v", result.Network)
	}
}

func TestMockScoring429BackoffAndContextCancel(t *testing.T) {
	t.Run("recovers and reduces request rate", func(t *testing.T) {
		mock := newMockScoringServer(t)
		mock.FailFirstRequests("/Korisnik/PretragaAjax", 1, "0")
		client := newTestClient(t, mock.server.URL)
		if err := client.Login(context.Background()); err != nil {
			t.Fatal(err)
		}
		result, err := client.ScrapeCompany(context.Background(), ScrapeRequest{
			Query:         "17162543",
			FetchSkraceni: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !result.HasFinancialData {
			t.Fatal("scrape did not recover after HTTP 429")
		}
		if got := mock.HitCount("/Korisnik/PretragaAjax"); got != 2 {
			t.Errorf("search hits = %d, want initial 429 and successful retry", got)
		}
		if client.currentRPS >= client.baseRPS {
			t.Errorf("request rate was not reduced after HTTP 429: %v", client.currentRPS)
		}
	})

	t.Run("cancellation interrupts Retry-After", func(t *testing.T) {
		mock := newMockScoringServer(t)
		mock.FailFirstRequests("/Firma/FinansijskiPodaci/skraceni/"+telekomSlug, 1, "2")
		client := newTestClient(t, mock.server.URL)
		if err := client.Login(context.Background()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cancelTimer := time.AfterFunc(30*time.Millisecond, cancel)
		defer cancelTimer.Stop()
		started := time.Now()
		_, err := client.FetchSkraceni(ctx, telekomSlug, domain.CurrencyEUR)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("FetchSkraceni() error = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(started); elapsed >= time.Second {
			t.Errorf("cancellation took too long during Retry-After: %s", elapsed)
		}
	})
}

func TestMockScoringSearchNotFound(t *testing.T) {
	mock := newMockScoringServer(t)
	client := newTestClient(t, mock.server.URL)
	if err := client.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.SearchCompany(context.Background(), "nepostojeca firma"); !errors.Is(err, ErrCompanyNotFound) {
		t.Fatalf("SearchCompany() error = %v, want ErrCompanyNotFound", err)
	}
}

func TestLiveScoringRSSmoke(t *testing.T) {
	if os.Getenv("SCORING_LIVE_TEST") != "1" {
		t.Skip("set SCORING_LIVE_TEST=1 to run the live scoring.rs smoke test")
	}

	username, password := liveScoringCredentials(t)
	client, err := NewClient(username, password, ClientConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	result, err := client.ScrapeCompany(context.Background(), ScrapeRequest{
		Query:          "17162543",
		Currency:       domain.CurrencyEUR,
		FetchSkraceni:  true,
		FetchKompletni: true,
		FetchNetwork:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Search.InternalID == "" {
		t.Fatal("live search returned no internal company ID")
	}
	if !result.HasFinancialData || !hasNonEmptyMetric(result.Financials, "Poslovni prihodi") ||
		!hasNonEmptyMetric(result.Financials, "Neto dug / EBITDA") {
		t.Errorf("live financial data is incomplete: available metrics=%d", len(result.Financials))
	}
	if result.Network == nil || len(result.Network.Owners) == 0 || len(result.Network.Directors) == 0 {
		t.Errorf("live network data is incomplete: network present=%v", result.Network != nil)
	}
}

func liveScoringCredentials(t *testing.T) (string, string) {
	t.Helper()
	username := strings.TrimSpace(os.Getenv("SCORING_USERNAME"))
	password := strings.TrimSpace(os.Getenv("SCORING_PASSWORD"))
	if username == "" || password == "" {
		data, err := os.ReadFile("../../.env")
		if err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				key, value, found := strings.Cut(strings.TrimSpace(line), "=")
				if !found {
					continue
				}
				value = strings.Trim(strings.TrimSpace(value), `"'`)
				switch strings.TrimSpace(key) {
				case "username":
					if username == "" {
						username = value
					}
				case "password":
					if password == "" {
						password = value
					}
				}
			}
		}
	}
	if username == "" || password == "" {
		t.Skip("live smoke test requires SCORING_USERNAME and SCORING_PASSWORD or credentials in ../../.env")
	}
	return username, password
}

func hasNonEmptyMetric(table domain.FinancialTable, metric string) bool {
	for _, value := range table[metric] {
		raw := strings.TrimSpace(value.Raw)
		if raw != "" && raw != "/" && raw != "-" {
			return true
		}
	}
	return false
}

func oneOf(value string, choices ...string) bool {
	for _, choice := range choices {
		if value == choice {
			return true
		}
	}
	return false
}
