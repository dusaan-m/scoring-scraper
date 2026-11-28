package scraper

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseSearchResultsBareRowsAndCompanyLinks(t *testing.T) {
	html := `<tr id="84976">
		<td colspan="10" class="item">
			<a href="/Firma/TELEKOM%20SRBIJA_84976" title=" PREDUZEĆE ZA TELEKOMUNIKACIJE TELEKOM SRBIJA "> TELEKOM SRBIJA </a>
			<a href="/Firma/FinansijskiPodaci">financial navigation</a>
			<a href="/Firma/FinansijskiPodaci/skraceni/FAKE_123">financial sub-route</a>
			<a href="/Korisnik/PretragaAjax?page=2">next</a>
			<a href="javascript:void(0)">script</a>
			<a href="#">fragment</a>
		</td>
	</tr>
	<tr class="data-row"><td> 17162543 </td><td> 100002887 </td></tr>`

	results, err := ParseSearchResults("http://www.scoring.rs/", []byte(html))
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1: %#v", len(results), results)
	}
	got := results[0]
	if got.CompanyURL != "http://www.scoring.rs/Firma/TELEKOM%20SRBIJA_84976" ||
		got.Slug != "TELEKOM%20SRBIJA_84976" ||
		got.InternalID != "84976" ||
		got.ResolvedName != "TELEKOM SRBIJA" ||
		got.FullName != "PREDUZEĆE ZA TELEKOMUNIKACIJE TELEKOM SRBIJA" ||
		got.MB != "17162543" ||
		got.PIB != "100002887" {
		t.Fatalf("unexpected result: %#v", got)
	}
}

func TestSelectBestMatch(t *testing.T) {
	results := []SearchResult{
		{CompanyURL: "/first", ResolvedName: "Other Company", MB: "17162543"},
		{CompanyURL: "/second", ResolvedName: "Telekom Srbija", FullName: "PREDUZEĆE ZA TELEKOMUNIKACIJE TELEKOM SRBIJA", MB: "00123456"},
	}

	if got, ok := SelectBestMatch(results, " 123456 "); !ok || got.CompanyURL != "/second" {
		t.Fatalf("numeric MB match = (%#v, %v), want /second", got, ok)
	}
	if got, ok := SelectBestMatch(results, " telekom srbija "); !ok || got.CompanyURL != "/second" {
		t.Fatalf("name match = (%#v, %v), want /second", got, ok)
	}
	prefixVsContains := []SearchResult{
		{CompanyURL: "/contains", ResolvedName: "Acme Query Holdings"},
		{CompanyURL: "/prefix", ResolvedName: "Query Acme"},
	}
	if got, ok := SelectBestMatch(prefixVsContains, "Query"); !ok || got.CompanyURL != "/prefix" {
		t.Fatalf("prefix should beat contains = (%#v, %v), want /prefix", got, ok)
	}
	if got, ok := SelectBestMatch(results, "unknown"); !ok || got.CompanyURL != "/first" {
		t.Fatalf("fallback match = (%#v, %v), want /first", got, ok)
	}
	if _, ok := SelectBestMatch(nil, "anything"); ok {
		t.Fatal("empty results should not produce a match")
	}
}

func TestParseSearchResultsSelectsMBFromPairedRows(t *testing.T) {
	html := `<tr><td><a href="/Firma/FIRST_1">First</a></td></tr>
		<tr class="data-row"><td>11111111</td><td>111</td></tr>
		<tr><td><a href="/Firma/SECOND_2">Second</a></td></tr>
		<tr class="data-row"><td>22222222</td><td>222</td></tr>`
	results, err := ParseSearchResults("http://www.scoring.rs", []byte(html))
	if err != nil {
		t.Fatal(err)
	}
	match, ok := SelectBestMatch(results, "22222222")
	if !ok || match.InternalID != "2" || match.MB != "22222222" || match.PIB != "222" {
		t.Fatalf("unexpected multi-row MB match: %#v (matched=%v)", match, ok)
	}
}

func TestExtractCompanySlugAndInternalID(t *testing.T) {
	tests := []struct {
		link string
		want string
	}{
		{"/Firma/TELEKOM%20SRBIJA_84976?tab=overview", "84976"},
		{"/Firma/FinansijskiPodaci/skraceni/TELEKOM_123/", "123"},
		{"/Firma/FinansijskiPodaciKompletni2021/TELEKOM_456?format=csv", "456"},
		{"/Firma/TELEKOM_invalid", ""},
		{"/Firma/company_12x", ""},
	}
	for _, test := range tests {
		if got := ExtractInternalID(test.link); got != test.want {
			t.Errorf("ExtractInternalID(%q) = %q, want %q", test.link, got, test.want)
		}
	}

	slugTests := []struct {
		link string
		want string
	}{
		{"/Firma/TELEKOM%20SRBIJA_84976?tab=overview", "TELEKOM%20SRBIJA_84976"},
		{"/Firma/FinansijskiPodaci/skraceni/TELEKOM_123/", "TELEKOM_123"},
		{"/Firma/FinansijskiPodaciKompletni2021/TELEKOM_456?format=csv", "TELEKOM_456"},
		{"/Firma/FinansijskiPodaci", ""},
		{"/Korisnik/PretragaAjax", ""},
	}
	for _, test := range slugTests {
		if got := ExtractSlug(test.link); got != test.want {
			t.Errorf("ExtractSlug(%q) = %q, want %q", test.link, got, test.want)
		}
	}
}

func TestSearchCompanyRequestAndNotFound(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/Korisnik/PretragaAjax" {
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			if !strings.Contains(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
				t.Errorf("unexpected content type: %q", r.Header.Get("Content-Type"))
			}
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("query") != "Telekom" || r.Form.Get("page") != "1" ||
				r.Form.Get("sort") != "0" || r.Form.Get("modal") != "false" {
				t.Errorf("unexpected form: %v", r.Form)
			}
			_, _ = fmt.Fprint(w, `<tr><td><a href="/Firma/TELEKOM_84976" title="Telekom Srbija">Telekom Srbija</a></td></tr>`)
		}))
		defer server.Close()

		client := newTestClient(t, server.URL)
		result, err := client.SearchCompany(context.Background(), " Telekom ")
		if err != nil {
			t.Fatal(err)
		}
		if result.InternalID != "84976" {
			t.Fatalf("InternalID = %q, want 84976", result.InternalID)
		}
	})

	t.Run("empty query", func(t *testing.T) {
		client := newTestClient(t, "http://example.test")
		if _, err := client.SearchCompany(context.Background(), " \t "); !errors.Is(err, ErrCompanyNotFound) {
			t.Fatalf("SearchCompany() error = %v, want ErrCompanyNotFound", err)
		}
	})

	t.Run("no results", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprint(w, `<tr><td>no company links</td></tr>`)
		}))
		defer server.Close()

		client := newTestClient(t, server.URL)
		if _, err := client.SearchCompany(context.Background(), "Missing"); !errors.Is(err, ErrCompanyNotFound) {
			t.Fatalf("SearchCompany() error = %v, want ErrCompanyNotFound", err)
		}
	})
}
