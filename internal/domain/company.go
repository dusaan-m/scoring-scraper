package domain

import (
	"encoding/json"
	"time"
)

const (
	CurrencyEUR = "EUR"
	CurrencyRSD = "RSD"
	CurrencyUSD = "USD"
)

// CurrencyCode returns the scoring.rs currency code for a currency.
func CurrencyCode(currency string) string {
	switch currency {
	case CurrencyEUR:
		return "978"
	case CurrencyRSD:
		return "941"
	case CurrencyUSD:
		return "840"
	default:
		return ""
	}
}

type CompanyInput struct {
	RowIndex          int               `json:"row_index"`
	MB                string            `json:"mb"`
	Naziv             string            `json:"naziv"`
	PrimaryIdentifier string            `json:"primary_identifier"`
	IdentifierType    string            `json:"identifier_type"`
	OriginalRow       map[string]string `json:"original_row"`
}

type MetricValue struct {
	Raw     string   `json:"raw"`
	Numeric *float64 `json:"numeric"`
}

type FinancialTable map[string]map[int]MetricValue

type Owner struct {
	Name       string   `json:"name"`
	EntityType string   `json:"entity_type"`
	Percent    *float64 `json:"percent"`
	RawPercent string   `json:"raw_percent"`
}

type NetworkData struct {
	Owners          []Owner         `json:"owners"`
	Directors       []string        `json:"directors"`
	RelatedEntities []string        `json:"related_entities"`
	Raw             json.RawMessage `json:"raw"`
}

type CachedCompany struct {
	MB                  string     `json:"mb"`
	Currency            string     `json:"currency"`
	InternalID          string     `json:"internal_id"`
	CompanyURL          string     `json:"company_url"`
	ResolvedName        string     `json:"resolved_name"`
	SkraceniJSON        string     `json:"skraceni_json"`
	KompletniJSON       string     `json:"kompletni_json"`
	OwnershipJSON       string     `json:"ownership_json"`
	NetworkJSON         string     `json:"network_json"`
	FinancialsFetchedAt *time.Time `json:"financials_fetched_at"`
	OwnershipFetchedAt  *time.Time `json:"ownership_fetched_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}
