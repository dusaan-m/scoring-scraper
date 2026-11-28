package scraper

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

// ParseSerbianNumber parses a number formatted using Serbian separators.
func ParseSerbianNumber(raw string) (*float64, bool) {
	value := strings.TrimFunc(raw, unicode.IsSpace)
	value = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, value)
	if value == "" || value == "/" || value == "-" ||
		strings.EqualFold(value, "N/A") {
		return nil, false
	}

	value = strings.TrimSuffix(value, "%")
	if value == "" {
		return nil, false
	}

	sign := ""
	if value[0] == '+' || value[0] == '-' {
		sign, value = value[:1], value[1:]
	}
	if value == "" {
		return nil, false
	}

	if strings.Contains(value, ",") {
		if strings.Count(value, ",") != 1 {
			return nil, false
		}
		parts := strings.SplitN(value, ",", 2)
		if !validSerbianInteger(parts[0], true) || !allASCIIDigits(parts[1]) {
			return nil, false
		}
		value = strings.ReplaceAll(parts[0], ".", "") + "." + parts[1]
	} else if strings.Contains(value, ".") {
		parts := strings.Split(value, ".")
		if len(parts) < 2 || !allASCIIDigits(parts[0]) {
			return nil, false
		}
		thousands := len(parts) > 2
		if len(parts) == 2 && len(parts[1]) == 3 {
			thousands = true
		}
		if thousands {
			if !validSerbianInteger(value, true) {
				return nil, false
			}
			value = strings.ReplaceAll(value, ".", "")
		} else {
			if len(parts) != 2 || !allASCIIDigits(parts[1]) {
				return nil, false
			}
		}
	} else if !allASCIIDigits(value) {
		return nil, false
	}

	number, err := strconv.ParseFloat(sign+value, 64)
	if err != nil {
		return nil, false
	}
	return &number, true
}

func validSerbianInteger(value string, grouped bool) bool {
	if !strings.Contains(value, ".") {
		return allASCIIDigits(value)
	}
	parts := strings.Split(value, ".")
	if !grouped || len(parts) < 2 || len(parts[0]) == 0 || len(parts[0]) > 3 ||
		!allASCIIDigits(parts[0]) {
		return false
	}
	for _, part := range parts[1:] {
		if len(part) != 3 || !allASCIIDigits(part) {
			return false
		}
	}
	return true
}

func allASCIIDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

// ParseFinancialCSV parses scoring.rs financial data into a metric/year table.
func ParseFinancialCSV(r io.Reader) (domain.FinancialTable, error) {
	content, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read financial CSV: %w", err)
	}
	content = bytes.TrimPrefix(content, []byte{0xef, 0xbb, 0xbf})

	reader := csv.NewReader(bytes.NewReader(content))
	reader.Comma = ';'
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	records, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("parse financial CSV: %w", err)
	}
	if len(records) < 2 {
		return nil, ErrNoFinancialData
	}

	headerIndex := -1
	var yearsByColumn map[int]int
	if len(records) > 3 {
		if years := financialYears(records[3]); len(years) > 0 {
			headerIndex, yearsByColumn = 3, years
		}
	}
	if headerIndex < 0 {
		for i := 0; i < len(records) && i < 10; i++ {
			if years := financialYears(records[i]); len(years) > 0 {
				headerIndex, yearsByColumn = i, years
				break
			}
		}
	}
	if headerIndex < 0 || len(yearsByColumn) == 0 {
		return nil, ErrNoFinancialData
	}

	table := make(domain.FinancialTable)
	for _, record := range records[headerIndex+1:] {
		if len(record) == 0 {
			continue
		}
		label := normalizeFinancialLabel(record[0])
		if label == "" {
			continue
		}
		values := make(map[int]domain.MetricValue)
		hasValue := false
		for column, year := range yearsByColumn {
			if column >= len(record) {
				continue
			}
			raw := strings.TrimSpace(record[column])
			if raw == "" {
				continue
			}
			hasValue = true
			numeric, ok := ParseSerbianNumber(raw)
			if !ok {
				numeric = nil
			}
			values[year] = domain.MetricValue{Raw: raw, Numeric: numeric}
		}
		if hasValue {
			if table[label] == nil {
				table[label] = make(map[int]domain.MetricValue)
			}
			for year, value := range values {
				table[label][year] = value
			}
		}
	}
	if len(table) == 0 {
		return nil, ErrNoFinancialData
	}
	return table, nil
}

func financialYears(record []string) map[int]int {
	years := make(map[int]int)
	for column := 1; column < len(record); column++ {
		raw := strings.TrimSpace(record[column])
		if len(raw) != 4 || !allASCIIDigits(raw) {
			continue
		}
		year, err := strconv.Atoi(raw)
		if err == nil && year >= 1900 && year <= 2100 {
			years[column] = year
		}
	}
	return years
}

func normalizeFinancialLabel(label string) string {
	label = strings.NewReplacer("\r", " ", "\n", " ").Replace(label)
	return strings.Join(strings.Fields(label), " ")
}

// MergeFinancialTables combines short-form and complete financial data.
func MergeFinancialTables(skraceni, kompletni domain.FinancialTable) domain.FinancialTable {
	merged := make(domain.FinancialTable, len(skraceni)+len(kompletni))
	for metric, years := range skraceni {
		merged[metric] = make(map[int]domain.MetricValue, len(years))
		for year, value := range years {
			merged[metric][year] = value
		}
	}
	for metric, years := range kompletni {
		if merged[metric] == nil {
			merged[metric] = make(map[int]domain.MetricValue, len(years))
		}
		for year, value := range years {
			if !hasFinancialValue(value) {
				continue
			}
			current, exists := merged[metric][year]
			if metric == "Neto dug / EBITDA" || !exists || !hasFinancialValue(current) {
				merged[metric][year] = value
			}
		}
	}
	return merged
}

func hasFinancialValue(value domain.MetricValue) bool {
	raw := strings.TrimSpace(value.Raw)
	return raw != "" && raw != "/"
}

// FetchSkraceni fetches and parses a company's short-form financial data.
func (c *ScoringClient) FetchSkraceni(
	ctx context.Context,
	companyLinkOrSlug, currency string,
) (domain.FinancialTable, error) {
	return c.fetchFinancials(ctx, companyLinkOrSlug, currency, "/Firma/FinansijskiPodaci/skraceni/")
}

// FetchKompletni2021 fetches and parses a company's complete financial data.
func (c *ScoringClient) FetchKompletni2021(
	ctx context.Context,
	companyLinkOrSlug, currency string,
) (domain.FinancialTable, error) {
	return c.fetchFinancials(ctx, companyLinkOrSlug, currency, "/Firma/FinansijskiPodaciKompletni2021/")
}

func (c *ScoringClient) fetchFinancials(
	ctx context.Context,
	companyLinkOrSlug, currency, endpoint string,
) (domain.FinancialTable, error) {
	slug, err := financialSlug(companyLinkOrSlug)
	if err != nil {
		return nil, err
	}
	currency = strings.TrimSpace(currency)
	if currency == "" {
		currency = domain.CurrencyEUR
	}
	currencyCode := domain.CurrencyCode(currency)
	if currencyCode == "" {
		return nil, fmt.Errorf("unknown currency %q", currency)
	}

	requestURL := c.cfg.BaseURL + endpoint + slug
	query := url.Values{
		"format":     {"csv1ep"},
		"sifraKursa": {currencyCode},
	}
	requestURL += "?" + query.Encode()
	resp, body, err := c.doAuthenticatedRequest(ctx, func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	})
	if err != nil {
		return nil, fmt.Errorf("fetch financial data: %w", err)
	}
	defer closeResponse(resp)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch financial data: unexpected HTTP status %d", resp.StatusCode)
	}
	table, err := ParseFinancialCSV(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	return table, nil
}

func financialSlug(companyLinkOrSlug string) (string, error) {
	input := strings.TrimSpace(companyLinkOrSlug)
	if input == "" {
		return "", errors.New("company slug must not be empty")
	}
	slug := input
	if strings.Contains(input, "/") {
		slug = ExtractSlug(input)
		if slug == "" {
			return "", fmt.Errorf("could not extract company slug from %q", input)
		}
	}
	decoded, err := url.PathUnescape(slug)
	if err != nil {
		return "", fmt.Errorf("invalid company slug %q: %w", slug, err)
	}
	return url.PathEscape(decoded), nil
}
