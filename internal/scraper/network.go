package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"golang.org/x/sync/errgroup"
)

const (
	EntityTypePerson  = "Person"
	EntityTypeCompany = "Company"
)

type networkResponse struct {
	Owners     []networkOwner   `json:"vlasnici"`
	Management []networkManager `json:"menadzment"`
	Subsidiary []networkCompany `json:"cerke"`
	Related    []networkCompany `json:"sestre"`
}

type networkOwner struct {
	LegalEntity *string `json:"PravnoLice"`
	Person      *struct {
		Name string `json:"Ime"`
	} `json:"VlasnikOsoba"`
	Percent *float64 `json:"Procenat"`
}

type networkManager struct {
	Name       string `json:"Ime"`
	NameAndAge string `json:"ImeGodine"`
	Function   string `json:"FirmaFunkcija"`
}

type networkCompany struct {
	Name     string   `json:"Naziv"`
	FullName string   `json:"NazivPun"`
	Percent  *float64 `json:"Procenat"`
}

// ParseNetworkJSON parses scoring.rs ownership and company-network data.
func ParseNetworkJSON(data []byte) (domain.NetworkData, error) {
	trimmed := strings.TrimSpace(string(data))
	var response networkResponse
	if err := json.Unmarshal([]byte(trimmed), &response); err != nil {
		return domain.NetworkData{}, fmt.Errorf("parse company network JSON: %w", err)
	}

	result := domain.NetworkData{
		Owners:          make([]domain.Owner, 0, len(response.Owners)),
		Directors:       make([]string, 0, len(response.Management)),
		RelatedEntities: make([]string, 0, len(response.Subsidiary)+len(response.Related)),
		Raw:             append(json.RawMessage(nil), trimmed...),
	}

	for _, owner := range response.Owners {
		name, entityType := "", ""
		if owner.Person != nil && strings.TrimSpace(owner.Person.Name) != "" {
			name, entityType = strings.TrimSpace(owner.Person.Name), EntityTypePerson
		} else if owner.LegalEntity != nil && strings.TrimSpace(*owner.LegalEntity) != "" {
			name, entityType = strings.TrimSpace(*owner.LegalEntity), EntityTypeCompany
		} else if owner.Percent != nil {
			name = "Unknown"
		} else {
			continue
		}

		resultOwner := domain.Owner{Name: name, EntityType: entityType}
		if owner.Percent != nil {
			percent := *owner.Percent
			resultOwner.Percent = &percent
			resultOwner.RawPercent = strconv.FormatFloat(percent, 'f', -1, 64) + "%"
		}
		result.Owners = append(result.Owners, resultOwner)
	}

	seenDirectors := make(map[string]struct{}, len(response.Management))
	for _, manager := range response.Management {
		name := strings.TrimSpace(manager.Name)
		if name == "" {
			name = strings.TrimSpace(manager.NameAndAge)
		}
		if name == "" {
			continue
		}
		role := strings.TrimSpace(manager.Function)
		if role != "" {
			name += " (" + role + ")"
		}
		if _, exists := seenDirectors[name]; exists {
			continue
		}
		seenDirectors[name] = struct{}{}
		result.Directors = append(result.Directors, name)
	}

	seenEntities := make(map[string]struct{}, len(response.Subsidiary)+len(response.Related))
	for _, company := range response.Subsidiary {
		name := networkCompanyName(company)
		if name == "" {
			continue
		}
		entity := name + " (Subsidiary)"
		if company.Percent != nil {
			entity = name + " (Subsidiary, " +
				strconv.FormatFloat(*company.Percent, 'f', -1, 64) + "%)"
		}
		appendUnique(&result.RelatedEntities, seenEntities, entity)
	}
	for _, company := range response.Related {
		name := networkCompanyName(company)
		if name != "" {
			appendUnique(&result.RelatedEntities, seenEntities, name+" (Related)")
		}
	}

	return result, nil
}

func networkCompanyName(company networkCompany) string {
	name := strings.TrimSpace(company.Name)
	if name == "" {
		name = strings.TrimSpace(company.FullName)
	}
	return name
}

func appendUnique(values *[]string, seen map[string]struct{}, value string) {
	if _, exists := seen[value]; exists {
		return
	}
	seen[value] = struct{}{}
	*values = append(*values, value)
}

// FormatOwnership formats owners and their reported shares for display.
func FormatOwnership(owners []domain.Owner) string {
	formatted := make([]string, 0, len(owners))
	for _, owner := range owners {
		name := strings.TrimSpace(owner.Name)
		if name == "" {
			continue
		}
		percent := strings.TrimSpace(owner.RawPercent)
		if percent == "" && owner.Percent != nil {
			percent = strconv.FormatFloat(*owner.Percent, 'f', -1, 64) + "%"
		} else if percent != "" && !strings.HasSuffix(percent, "%") {
			percent += "%"
		}
		if percent != "" {
			name += " " + percent
		}
		formatted = append(formatted, name)
	}
	return strings.Join(formatted, "; ")
}

// FetchNetwork fetches ownership and related-company data for a scoring.rs company.
func (c *ScoringClient) FetchNetwork(
	ctx context.Context,
	companyURL, internalID string,
) (domain.NetworkData, error) {
	internalID = strings.TrimSpace(internalID)
	if internalID == "" && strings.TrimSpace(companyURL) != "" {
		internalID = ExtractInternalID(companyURL)
	}
	if internalID == "" {
		return domain.NetworkData{}, fmt.Errorf("fetch company network: internal company ID is required")
	}

	requestURL := c.cfg.BaseURL + "/Firma/PodaciZaPaukovuMrezuFirme?" +
		url.Values{"id": {internalID}}.Encode()
	resp, body, err := c.doAuthenticatedRequest(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		if companyURL != "" {
			req.Header.Set("Referer", companyURL)
		}
		return req, nil
	})
	if err != nil {
		return domain.NetworkData{}, fmt.Errorf("fetch company network: %w", err)
	}
	defer closeResponse(resp)
	if resp.StatusCode != http.StatusOK {
		return domain.NetworkData{}, fmt.Errorf("fetch company network: unexpected HTTP status %d", resp.StatusCode)
	}
	return ParseNetworkJSON(body)
}

// ScrapeRequest selects the data sources to retrieve for a company.
type ScrapeRequest struct {
	Query          string
	Currency       string
	FetchSkraceni  bool
	FetchKompletni bool
	FetchNetwork   bool
	Categories     []string
}

// ScrapeResult contains company search details and the requested scraped data.
type ScrapeResult struct {
	Search           SearchResult
	Currency         string
	Skraceni         domain.FinancialTable
	Kompletni        domain.FinancialTable
	Financials       domain.FinancialTable
	Network          *domain.NetworkData
	HasFinancialData bool
	Warnings         []string
}

// ScrapeCompany searches for a company, then fetches the requested sources concurrently.
func (c *ScoringClient) ScrapeCompany(
	ctx context.Context,
	req ScrapeRequest,
) (*ScrapeResult, error) {
	search, err := c.SearchCompany(ctx, req.Query)
	if err != nil {
		return nil, err
	}

	if !req.FetchSkraceni && !req.FetchKompletni && !req.FetchNetwork {
		if len(req.Categories) > 0 {
			req.FetchSkraceni = domain.RequiresSkraceni(req.Categories)
			req.FetchKompletni = domain.RequiresKompletni(req.Categories)
			req.FetchNetwork = domain.RequiresNetwork(req.Categories)
		}
		if !req.FetchSkraceni && !req.FetchKompletni && !req.FetchNetwork {
			req.FetchSkraceni = true
		}
	}
	currency := strings.TrimSpace(req.Currency)
	if currency == "" {
		currency = domain.CurrencyEUR
	}

	result := &ScrapeResult{Search: search, Currency: currency}
	group, groupCtx := errgroup.WithContext(ctx)
	var skraceniWarning, kompletniWarning string

	if req.FetchSkraceni {
		group.Go(func() error {
			table, err := c.FetchSkraceni(groupCtx, search.CompanyURL, currency)
			if errors.Is(err, ErrNoFinancialData) {
				skraceniWarning = "skraceni: no financial data"
				return nil
			}
			if err != nil {
				return fmt.Errorf("fetch skraceni: %w", err)
			}
			result.Skraceni = table
			return nil
		})
	}
	if req.FetchKompletni {
		group.Go(func() error {
			table, err := c.FetchKompletni2021(groupCtx, search.CompanyURL, currency)
			if errors.Is(err, ErrNoFinancialData) {
				kompletniWarning = "kompletni2021: no financial data"
				return nil
			}
			if err != nil {
				return fmt.Errorf("fetch kompletni2021: %w", err)
			}
			result.Kompletni = table
			return nil
		})
	}
	if req.FetchNetwork {
		group.Go(func() error {
			network, err := c.FetchNetwork(groupCtx, search.CompanyURL, search.InternalID)
			if err != nil {
				return fmt.Errorf("fetch network: %w", err)
			}
			result.Network = &network
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}

	if skraceniWarning != "" {
		result.Warnings = append(result.Warnings, skraceniWarning)
	}
	if kompletniWarning != "" {
		result.Warnings = append(result.Warnings, kompletniWarning)
	}
	result.Financials = MergeFinancialTables(result.Skraceni, result.Kompletni)
	result.HasFinancialData = len(result.Financials) > 0
	return result, nil
}
