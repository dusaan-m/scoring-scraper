package scraper

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

func TestParseSerbianNumber(t *testing.T) {
	tests := []struct {
		raw    string
		want   float64
		wantOK bool
	}{
		{raw: "1.432.403.342", want: 1432403342, wantOK: true},
		{raw: "-509.696,20", want: -509696.20, wantOK: true},
		{raw: "48,62%", want: 48.62, wantOK: true},
		{raw: "0,23", want: 0.23, wantOK: true},
		{raw: "-0,03", want: -0.03, wantOK: true},
		{raw: "53457,00", want: 53457, wantOK: true},
		{raw: "10.639", want: 10639, wantOK: true},
		{raw: "12.5", want: 12.5, wantOK: true},
		{raw: "166", want: 166, wantOK: true},
		{raw: " +1 234,50 ", want: 1234.5, wantOK: true},
		{raw: "", wantOK: false},
		{raw: "/", wantOK: false},
		{raw: "-", wantOK: false},
		{raw: "N/A", wantOK: false},
		{raw: "n/a", wantOK: false},
		{raw: "CCC", wantOK: false},
		{raw: "VELIKO", wantOK: false},
		{raw: "opasnost", wantOK: false},
		{raw: "12abc", wantOK: false},
		{raw: "1.23.456", wantOK: false},
	}
	for _, test := range tests {
		t.Run(fmt.Sprintf("%q", test.raw), func(t *testing.T) {
			got, ok := ParseSerbianNumber(test.raw)
			if ok != test.wantOK {
				t.Fatalf("ParseSerbianNumber(%q) ok = %v, want %v", test.raw, ok, test.wantOK)
			}
			if test.wantOK && (got == nil || *got != test.want) {
				t.Fatalf("ParseSerbianNumber(%q) = %v, want %v", test.raw, got, test.want)
			}
			if !test.wantOK && got != nil {
				t.Fatalf("ParseSerbianNumber(%q) = %v, want nil", test.raw, *got)
			}
		})
	}
}

func TestParseFinancialCSV(t *testing.T) {
	t.Run("skraceni", func(t *testing.T) {
		csv := "TELEKOM SRBIJA\nMB: 17162543\nPIB: 100002887\n;2023;2024\nUkupna aktiva;1.432.403.342;2.000\nNeto dug / EBITDA;/;0,23\nBILANS STANJA;;\nScoring;CCC;VELIKO\n"
		table, err := ParseFinancialCSV(strings.NewReader(csv))
		if err != nil {
			t.Fatal(err)
		}
		if value := table["Ukupna aktiva"][2023]; value.Raw != "1.432.403.342" ||
			value.Numeric == nil || *value.Numeric != 1432403342 {
			t.Fatalf("unexpected total assets: %+v", value)
		}
		if value := table["Neto dug / EBITDA"][2023]; value.Raw != "/" || value.Numeric != nil {
			t.Fatalf("unexpected missing ratio: %+v", value)
		}
		if value := table["Scoring"][2024]; value.Raw != "VELIKO" || value.Numeric != nil {
			t.Fatalf("unexpected text value: %+v", value)
		}
		if _, exists := table["BILANS STANJA"]; exists {
			t.Fatal("section header should be omitted")
		}
	})

	t.Run("kompletni multiline labels", func(t *testing.T) {
		csv := "TELEKOM SRBIJA\nMB: 17162543\nPIB: 100002887\n;2021;2022\n\"B. STALNA IMOVINA \r\n(0003 + 0009 + 0017 + 0018 + 0028)\";10;20\n\"Neto dug / EBITDA\";0,23;0,30\n"
		table, err := ParseFinancialCSV(strings.NewReader(csv))
		if err != nil {
			t.Fatal(err)
		}
		label := "B. STALNA IMOVINA (0003 + 0009 + 0017 + 0018 + 0028)"
		if value, ok := table[label][2021]; !ok || value.Raw != "10" {
			t.Fatalf("multiline label not normalized: %#v", table)
		}
		if value := table["Neto dug / EBITDA"][2022]; value.Numeric == nil || *value.Numeric != 0.3 {
			t.Fatalf("unexpected parsed ratio: %+v", value)
		}
	})

	t.Run("shifted year header", func(t *testing.T) {
		csv := "company\nMB: 1\nnot header\nextra row\n;2018;2019\nMetric;1;2\n"
		table, err := ParseFinancialCSV(strings.NewReader(csv))
		if err != nil {
			t.Fatal(err)
		}
		if value := table["Metric"][2019]; value.Raw != "2" {
			t.Fatalf("unexpected shifted-header table: %#v", table)
		}
	})

	t.Run("BOM", func(t *testing.T) {
		csv := "\ufeffcompany\nMB: 1\nPIB: 2\n;2024\nMetric;166\n"
		table, err := ParseFinancialCSV(strings.NewReader(csv))
		if err != nil || table["Metric"][2024].Raw != "166" {
			t.Fatalf("ParseFinancialCSV with BOM = (%#v, %v)", table, err)
		}
	})

	for _, csv := range []string{
		"",
		"company\nMB: 1\nPIB: 2\n",
		"company\nMB: 1\nPIB: 2\n;2024\n",
		"company\nMB: 1\nPIB: 2\n;2024\n;;\n",
	} {
		_, err := ParseFinancialCSV(strings.NewReader(csv))
		if !errors.Is(err, ErrNoFinancialData) {
			t.Errorf("ParseFinancialCSV(%q) error = %v, want ErrNoFinancialData", csv, err)
		}
	}
}

func TestMergeFinancialTables(t *testing.T) {
	number := func(value float64) *float64 { return &value }
	skraceni := domain.FinancialTable{
		"Neto dug / EBITDA": {
			2022: {Raw: "/", Numeric: nil},
			2023: {Raw: "1,2", Numeric: number(1.2)},
		},
		"Ukupna aktiva": {2022: {Raw: "100", Numeric: number(100)}},
		"Only short":    {2022: {Raw: "keep"}},
	}
	kompletni := domain.FinancialTable{
		"Neto dug / EBITDA": {
			2022: {Raw: "0,23", Numeric: number(0.23)},
			2023: {Raw: "0,30", Numeric: number(0.3)},
			2024: {Raw: "/", Numeric: nil},
		},
		"Ukupna aktiva": {2022: {Raw: "200", Numeric: number(200)}, 2023: {Raw: "300"}},
		"Only complete": {2022: {Raw: "new"}},
	}
	merged := MergeFinancialTables(skraceni, kompletni)
	if got := merged["Neto dug / EBITDA"][2022].Raw; got != "0,23" {
		t.Errorf("missing ratio not filled: %q", got)
	}
	if got := merged["Neto dug / EBITDA"][2023].Raw; got != "0,30" {
		t.Errorf("ratio not overridden: %q", got)
	}
	if got := merged["Ukupna aktiva"][2022].Raw; got != "100" {
		t.Errorf("non-ratio metric should retain short value: %q", got)
	}
	if got := merged["Ukupna aktiva"][2023].Raw; got != "300" {
		t.Errorf("missing year not filled: %q", got)
	}
	if got := merged["Only short"][2022].Raw; got != "keep" {
		t.Errorf("short-only metric lost: %q", got)
	}
	if got := merged["Only complete"][2022].Raw; got != "new" {
		t.Errorf("complete-only metric not added: %q", got)
	}
	if got := skraceni["Neto dug / EBITDA"][2023].Raw; got != "1,2" {
		t.Errorf("merge mutated input table: %q", got)
	}
	if len(MergeFinancialTables(nil, nil)) != 0 ||
		MergeFinancialTables(nil, kompletni)["Only complete"][2022].Raw != "new" ||
		MergeFinancialTables(skraceni, nil)["Only short"][2022].Raw != "keep" {
		t.Fatal("merge did not safely handle nil tables")
	}
}

func TestFetchFinancialsCurrencyAndEndpoint(t *testing.T) {
	currencies := []struct {
		name string
		code string
		call func(*ScoringClient, string) (domain.FinancialTable, error)
	}{
		{"EUR", "978", func(client *ScoringClient, slug string) (domain.FinancialTable, error) {
			return client.FetchSkraceni(context.Background(), slug, "EUR")
		}},
		{"RSD", "941", func(client *ScoringClient, slug string) (domain.FinancialTable, error) {
			return client.FetchSkraceni(context.Background(), "/Firma/TELEKOM_1", "RSD")
		}},
		{"USD", "840", func(client *ScoringClient, slug string) (domain.FinancialTable, error) {
			return client.FetchKompletni2021(context.Background(), slug, "USD")
		}},
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		expectedPath := "/Firma/FinansijskiPodaci/skraceni/TELEKOM_1"
		if requests == 3 {
			expectedPath = "/Firma/FinansijskiPodaciKompletni2021/TELEKOM_1"
		}
		if r.URL.Path != expectedPath || r.URL.Query().Get("format") != "csv1ep" {
			t.Errorf("unexpected financial request: %s %s", r.Method, r.URL.String())
		}
		wantCode := []string{"978", "941", "840", "978"}[requests-1]
		if got := r.URL.Query().Get("sifraKursa"); got != wantCode {
			t.Errorf("sifraKursa = %q, want %q", got, wantCode)
		}
		_, _ = fmt.Fprint(w, "Company\nMB: 1\nPIB: 2\n;2024\nMetric;10\n")
	}))
	defer server.Close()
	client := newTestClient(t, server.URL)

	for i, test := range currencies {
		t.Run(test.name, func(t *testing.T) {
			if _, err := test.call(client, "TELEKOM_1"); err != nil {
				t.Fatal(err)
			}
			if requests != i+1 {
				t.Fatalf("request count = %d, want %d", requests, i+1)
			}
		})
	}

	t.Run("empty currency defaults to EUR", func(t *testing.T) {
		_, err := client.FetchSkraceni(context.Background(), "TELEKOM_1", "")
		if err != nil {
			t.Fatal(err)
		}
		if requests != 4 {
			t.Fatalf("default currency did not request data, requests=%d", requests)
		}
	})
	t.Run("invalid currency rejected", func(t *testing.T) {
		if _, err := client.FetchSkraceni(context.Background(), "TELEKOM_1", "GBP"); err == nil {
			t.Fatal("expected invalid currency error")
		}
		if requests != 4 {
			t.Fatalf("invalid currency made a request, requests=%d", requests)
		}
	})
}

func TestFetchFinancialsRejectsNonOKStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer server.Close()
	client := newTestClient(t, server.URL)
	if _, err := client.FetchSkraceni(context.Background(), "TELEKOM_1", "EUR"); err == nil {
		t.Fatal("expected non-200 response error")
	}
}
