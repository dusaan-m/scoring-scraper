package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

func TestParseNetworkJSON(t *testing.T) {
	raw := []byte(` 
		{
			"vlasnici": [
				{"PravnoLice":"  ACME DOO  ","Procenat":58.11032},
				{"VlasnikOsoba":{"Ime":"  Ana Petrović "},"PravnoLice":"ignored","Procenat":100},
				{"PravnoLice":" ","Procenat":0.5},
				{"Procenat":null},
				{"VlasnikOsoba":{"Ime":" "},"PravnoLice":"Fallback","Procenat":null}
			],
			"menadzment": [
				{"Ime":" RADIŠA ĐURĐEVIĆ ","ImeGodine":"fallback","FirmaFunkcija":" DIREKTOR "},
				{"Ime":"RADIŠA ĐURĐEVIĆ","ImeGodine":"ignored","FirmaFunkcija":"DIREKTOR"},
				{"Ime":"","ImeGodine":"  ANA (44) ","FirmaFunkcija":""}
			],
			"cerke": [
				{"Naziv":" Subsidiary A ","NazivPun":"Full A","Procenat":100},
				{"Naziv":"","NazivPun":"Full B","Procenat":0.26015}
			],
			"sestre": [
				{"Naziv":" Related A ","NazivPun":"Full related"},
				{"Naziv":"Subsidiary A","NazivPun":"duplicate, distinct kind"}
			]
		}
	 `)
	got, err := ParseNetworkJSON(raw)
	if err != nil {
		t.Fatal(err)
	}

	if len(got.Owners) != 4 {
		t.Fatalf("owners = %+v, want four usable owners", got.Owners)
	}
	if owner := got.Owners[0]; owner.Name != "ACME DOO" || owner.EntityType != EntityTypeCompany ||
		owner.Percent == nil || *owner.Percent != 58.11032 || owner.RawPercent != "58.11032%" {
		t.Errorf("legal entity owner = %+v", owner)
	}
	if owner := got.Owners[1]; owner.Name != "Ana Petrović" || owner.EntityType != EntityTypePerson ||
		owner.Percent == nil || *owner.Percent != 100 || owner.RawPercent != "100%" {
		t.Errorf("natural person owner = %+v", owner)
	}
	if owner := got.Owners[2]; owner.Name != "Unknown" || owner.Percent == nil || *owner.Percent != 0.5 {
		t.Errorf("unknown owner = %+v", owner)
	}
	if owner := got.Owners[3]; owner.Name != "Fallback" || owner.EntityType != EntityTypeCompany || owner.Percent != nil {
		t.Errorf("legal name fallback = %+v", owner)
	}
	if want := []string{"RADIŠA ĐURĐEVIĆ (DIREKTOR)", "ANA (44)"}; !reflect.DeepEqual(got.Directors, want) {
		t.Errorf("directors = %v, want %v", got.Directors, want)
	}
	wantEntities := []string{
		"Subsidiary A (Subsidiary, 100%)",
		"Full B (Subsidiary, 0.26015%)",
		"Related A (Related)",
		"Subsidiary A (Related)",
	}
	if !reflect.DeepEqual(got.RelatedEntities, wantEntities) {
		t.Errorf("related entities = %v, want %v", got.RelatedEntities, wantEntities)
	}
	if !json.Valid(got.Raw) || string(got.Raw) != strings.TrimSpace(string(raw)) {
		t.Errorf("Raw = %q, want original trimmed JSON", got.Raw)
	}
	raw[0] = 'x'
	if !json.Valid(got.Raw) {
		t.Error("Raw aliases the input buffer")
	}
}

func TestParseNetworkJSONNullAndEmptyArrays(t *testing.T) {
	for _, input := range []string{
		`{"vlasnici":null,"menadzment":null,"cerke":null,"sestre":null}`,
		`{}`,
		`null`,
	} {
		got, err := ParseNetworkJSON([]byte(input))
		if err != nil {
			t.Errorf("ParseNetworkJSON(%s): %v", input, err)
			continue
		}
		if len(got.Owners) != 0 || len(got.Directors) != 0 || len(got.RelatedEntities) != 0 {
			t.Errorf("ParseNetworkJSON(%s) returned unexpected entries: %+v", input, got)
		}
	}
	if _, err := ParseNetworkJSON([]byte(`{"vlasnici":[`)); err == nil {
		t.Fatal("expected malformed JSON error")
	}
}

func TestFormatOwnership(t *testing.T) {
	percent := 41.89
	owners := []domain.Owner{
		{Name: " Owner 1 ", RawPercent: "58.11%"},
		{Name: "Owner 2", Percent: &percent},
		{Name: "Owner 3"},
	}
	if got, want := FormatOwnership(owners), "Owner 1 58.11%; Owner 2 41.89%; Owner 3"; got != want {
		t.Errorf("FormatOwnership() = %q, want %q", got, want)
	}
	if got := FormatOwnership(nil); got != "" {
		t.Errorf("FormatOwnership(nil) = %q, want empty", got)
	}
}

func TestFetchNetworkRequest(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/Firma/PodaciZaPaukovuMrezuFirme" ||
			r.URL.Query().Get("id") != "84976" {
			t.Errorf("unexpected network request: %s %s", r.Method, r.URL.String())
		}
		if got := r.Header.Get("Accept"); got != "application/json, text/javascript, */*; q=0.01" {
			t.Errorf("Accept = %q", got)
		}
		if got := r.Header.Get("X-Requested-With"); got != "XMLHttpRequest" {
			t.Errorf("X-Requested-With = %q", got)
		}
		if got := r.Header.Get("Referer"); got != server.URL+"/Firma/TELEKOM_84976" {
			t.Errorf("Referer = %q", got)
		}
		_, _ = fmt.Fprint(w, `{"vlasnici":[]}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.FetchNetwork(context.Background(), server.URL+"/Firma/TELEKOM_84976", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Raw) == 0 {
		t.Fatal("expected parsed network response")
	}

	if _, err := client.FetchNetwork(context.Background(), "", ""); err == nil ||
		!strings.Contains(err.Error(), "internal company ID") {
		t.Errorf("FetchNetwork without ID error = %v", err)
	}
}

func TestScrapeCompanyParallelFetch(t *testing.T) {
	arrived := make(chan string, 3)
	release := make(chan struct{})
	var releaseOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Korisnik/PretragaAjax":
			_, _ = fmt.Fprint(w, `<tr><td><a href="/Firma/TELEKOM_84976" title="Telekom Srbija">Telekom Srbija</a></td></tr>`)
		case "/Firma/FinansijskiPodaci/skraceni/TELEKOM_84976":
			arrived <- "skraceni"
			<-release
			_, _ = fmt.Fprint(w, "Company\nMB: 1\nPIB: 2\n;2024\nUkupna aktiva;100\n")
		case "/Firma/FinansijskiPodaciKompletni2021/TELEKOM_84976":
			arrived <- "kompletni"
			<-release
			_, _ = fmt.Fprint(w, "Company\nMB: 1\nPIB: 2\n;2024\nNeto dug / EBITDA;2,5\n")
		case "/Firma/PodaciZaPaukovuMrezuFirme":
			arrived <- "network"
			<-release
			_, _ = fmt.Fprint(w, `{"vlasnici":[{"PravnoLice":"ACME","Procenat":100}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	type scrapeResponse struct {
		result *ScrapeResult
		err    error
	}
	done := make(chan scrapeResponse, 1)
	go func() {
		result, err := client.ScrapeCompany(context.Background(), ScrapeRequest{
			Query:          "Telekom",
			Currency:       domain.CurrencyRSD,
			FetchSkraceni:  true,
			FetchKompletni: true,
			FetchNetwork:   true,
		})
		done <- scrapeResponse{result: result, err: err}
	}()

	seen := make(map[string]bool)
	for range 3 {
		seen[<-arrived] = true
	}
	releaseOnce.Do(func() { close(release) })
	response := <-done
	if response.err != nil {
		t.Fatal(response.err)
	}
	if len(seen) != 3 {
		t.Fatalf("fetches were not all started concurrently: %v", seen)
	}
	result := response.result
	if result.Search.InternalID != "84976" || result.Currency != domain.CurrencyRSD {
		t.Errorf("search/currency result = %+v / %q", result.Search, result.Currency)
	}
	if !result.HasFinancialData || result.Financials["Ukupna aktiva"][2024].Raw != "100" ||
		result.Financials["Neto dug / EBITDA"][2024].Raw != "2,5" {
		t.Errorf("merged financial result = %+v", result)
	}
	if result.Network == nil || result.Network.Owners[0].Name != "ACME" {
		t.Errorf("network result = %+v", result.Network)
	}
}

func TestScrapeCompanyNoFinancialDataDoesNotFailNetwork(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Korisnik/PretragaAjax":
			_, _ = fmt.Fprint(w, `<tr><td><a href="/Firma/TELEKOM_84976">Telekom</a></td></tr>`)
		case "/Firma/FinansijskiPodaci/skraceni/TELEKOM_84976",
			"/Firma/FinansijskiPodaciKompletni2021/TELEKOM_84976":
			_, _ = fmt.Fprint(w, "no data")
		case "/Firma/PodaciZaPaukovuMrezuFirme":
			_, _ = fmt.Fprint(w, `{"menadzment":[{"Ime":"Director","FirmaFunkcija":"CEO"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	result, err := newTestClient(t, server.URL).ScrapeCompany(context.Background(), ScrapeRequest{
		Query:      "Telekom",
		Categories: []string{"Scoring", "Neto dug / EBITDA", "Directors"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.HasFinancialData || len(result.Financials) != 0 {
		t.Errorf("expected no financial data, got %+v", result.Financials)
	}
	if result.Network == nil || !reflect.DeepEqual(result.Network.Directors, []string{"Director (CEO)"}) {
		t.Errorf("network request did not succeed: %+v", result.Network)
	}
	if len(result.Warnings) != 2 {
		t.Errorf("warnings = %v, want both missing-financial-data warnings", result.Warnings)
	}
	defaultResult, err := newTestClient(t, server.URL).ScrapeCompany(context.Background(), ScrapeRequest{
		Query:      "Telekom",
		Categories: []string{"unknown category"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(defaultResult.Warnings) != 1 || defaultResult.Warnings[0] != "skraceni: no financial data" {
		t.Errorf("unknown-only categories should default to skraceni, warnings = %v", defaultResult.Warnings)
	}
}

func TestScrapeCompanyDefaultsToSkraceniWithoutCategories(t *testing.T) {
	skraceniRequested := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Korisnik/PretragaAjax":
			_, _ = fmt.Fprint(w, `<tr><td><a href="/Firma/TELEKOM_84976">Telekom</a></td></tr>`)
		case "/Firma/FinansijskiPodaci/skraceni/TELEKOM_84976":
			skraceniRequested <- struct{}{}
			_, _ = fmt.Fprint(w, "Company\nMB: 1\nPIB: 2\n;2024\nUkupna aktiva;100\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	result, err := newTestClient(t, server.URL).ScrapeCompany(context.Background(), ScrapeRequest{
		Query: "Telekom",
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-skraceniRequested:
	default:
		t.Fatal("expected skraceni endpoint to be fetched by default")
	}
	if !result.HasFinancialData || result.Financials["Ukupna aktiva"][2024].Raw != "100" {
		t.Errorf("unexpected default financial result: %+v", result)
	}
}

func TestScrapeCompanyRealFetchErrorIsFatal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Korisnik/PretragaAjax":
			_, _ = fmt.Fprint(w, `<tr><td><a href="/Firma/TELEKOM_84976">Telekom</a></td></tr>`)
		case "/Firma/FinansijskiPodaci/skraceni/TELEKOM_84976":
			http.Error(w, "failed", http.StatusBadRequest)
		default:
			_, _ = fmt.Fprint(w, "Company\nMB: 1\nPIB: 2\n;2024\nMetric;1\n")
		}
	}))
	defer server.Close()

	_, err := newTestClient(t, server.URL).ScrapeCompany(context.Background(), ScrapeRequest{
		Query:         "Telekom",
		FetchSkraceni: true,
	})
	if err == nil || errors.Is(err, ErrNoFinancialData) {
		t.Fatalf("real endpoint failure should be fatal, got %v", err)
	}
}
