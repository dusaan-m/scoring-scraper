package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/analytics"
	"github.com/dusaan-m/scoring-scraper/internal/crypto"
	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/export"
	"github.com/dusaan-m/scoring-scraper/internal/input"
	"github.com/dusaan-m/scoring-scraper/internal/scraper"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/web/views"
)

type resolvedLookup struct {
	Result   views.LookupResultProps
	Merged   domain.FinancialTable
	Years    []int
	Network  *domain.NetworkData
	MB       string
	Name     string
	Currency string
}

func (s *server) handleLookupGet(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("q"))
	currency := normalizeCurrency(r.URL.Query().Get("currency"))
	forceFresh := parseBoolParam(r.URL.Query().Get("force_fresh"))

	props := views.LookupPageProps{
		Layout:     s.layoutProps(r, "Quick Lookup", "lookup"),
		Query:      query,
		Currency:   currency,
		ForceFresh: forceFresh,
	}

	if query != "" {
		resolved, err := s.resolveSingleCompany(r.Context(), session, query, currency, forceFresh)
		if err != nil {
			res := views.LookupResultProps{Query: query, Currency: currency, Error: err.Error()}
			props.InitialResult = &res
		} else {
			props.InitialResult = &resolved.Result
		}
	}

	renderTempl(w, r, http.StatusOK, views.LookupPage(props))
}

func (s *server) handleLookupSearchPost(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Invalid search request."))
		return
	}

	query := strings.TrimSpace(r.FormValue("query"))
	if query == "" {
		renderTempl(w, r, http.StatusUnprocessableEntity, views.ErrorAlert("Please enter an MB number or company name."))
		return
	}
	currency := normalizeCurrency(r.FormValue("currency"))
	forceFresh := parseBoolParam(r.FormValue("force_fresh"))

	resolved, err := s.resolveSingleCompany(r.Context(), session, query, currency, forceFresh)
	if err != nil {
		renderTempl(w, r, http.StatusOK, views.LookupResultCard(views.LookupResultProps{
			Query:    query,
			Currency: currency,
			Error:    err.Error(),
		}))
		return
	}
	renderTempl(w, r, http.StatusOK, views.LookupResultCard(resolved.Result))
}

func (s *server) handleLookupExportGet(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		http.Error(w, "Query parameter q is required", http.StatusBadRequest)
		return
	}
	currency := normalizeCurrency(r.URL.Query().Get("currency"))

	resolved, err := s.resolveSingleCompany(r.Context(), session, query, currency, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	allCategories := make([]string, 0, len(domain.AllMetrics()))
	for _, m := range domain.AllMetrics() {
		allCategories = append(allCategories, m.Key)
	}

	var buf bytes.Buffer
	if err := export.ExportSingleCompany(
		&buf,
		resolved.Currency,
		resolved.MB,
		resolved.Name,
		resolved.Years,
		allCategories,
		resolved.Merged,
		resolved.Network,
		len(resolved.Years) >= 2,
	); err != nil {
		s.logger.ErrorContext(r.Context(), "export single company failed", "query", query, "error", err)
		http.Error(w, "Failed to generate company workbook.", http.StatusInternalServerError)
		return
	}

	baseName := sanitizeDownloadFilename(firstNonEmpty(resolved.MB, resolved.Name, "company"))
	filename := fmt.Sprintf("%s_%s.xlsx", baseName, resolved.Currency)
	w.Header().Set("Content-Type", xlsxContentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (s *server) resolveSingleCompany(
	ctx context.Context,
	session crypto.SessionPayload,
	query, currency string,
	forceFresh bool,
) (*resolvedLookup, error) {
	normMB := normalizeLookupMB(query)
	if !forceFresh && normMB != "" && s.deps.Store != nil {
		if cached, err := s.deps.Store.GetCachedCompany(ctx, normMB, currency); err == nil && cached != nil {
			finTTL := time.Duration(max(s.deps.Config.CacheFinancialsTTLHours, 168)) * time.Hour
			ownTTL := time.Duration(max(s.deps.Config.CacheOwnershipTTLHours, 168)) * time.Hour
			now := time.Now().UTC()
			if store.IsFinancialsFresh(cached, finTTL, now) && store.IsOwnershipFresh(cached, ownTTL, now) &&
				(strings.TrimSpace(cached.SkraceniJSON) != "" || strings.TrimSpace(cached.KompletniJSON) != "") {
				var skraceni, kompletni domain.FinancialTable
				if strings.TrimSpace(cached.SkraceniJSON) != "" {
					_ = json.Unmarshal([]byte(cached.SkraceniJSON), &skraceni)
				}
				if strings.TrimSpace(cached.KompletniJSON) != "" {
					_ = json.Unmarshal([]byte(cached.KompletniJSON), &kompletni)
				}
				var network domain.NetworkData
				if strings.TrimSpace(cached.NetworkJSON) != "" {
					_ = json.Unmarshal([]byte(cached.NetworkJSON), &network)
				} else if strings.TrimSpace(cached.OwnershipJSON) != "" {
					_ = json.Unmarshal([]byte(cached.OwnershipJSON), &network.Owners)
				}

				fetchedAt := cached.UpdatedAt.Local().Format("2006-01-02 15:04")
				return buildResolvedLookup(query, currency, cached.MB, "", cached.ResolvedName, "", cached.CompanyURL, fetchedAt, true, nil, skraceni, kompletni, &network), nil
			}
		}
	}

	client, err := s.clientFactory(session.Username, session.Password)
	if err != nil {
		return nil, fmt.Errorf("initialize scoring.rs client: %w", err)
	}
	if err := client.Login(ctx); err != nil {
		if errors.Is(err, scraper.ErrInvalidCredentials) {
			return nil, errors.New("Your scoring.rs session credentials were rejected. Please sign in again.")
		}
		return nil, fmt.Errorf("scoring.rs login failed: %w", err)
	}

	searchQuery := firstNonEmpty(normMB, input.NormalizeNaziv(query), query)
	res, err := client.ScrapeCompany(ctx, scraper.ScrapeRequest{
		Query:          searchQuery,
		Currency:       currency,
		FetchSkraceni:  true,
		FetchKompletni: true,
		FetchNetwork:   true,
	})
	if err != nil {
		if errors.Is(err, scraper.ErrCompanyNotFound) {
			return nil, fmt.Errorf("No company found matching %q.", query)
		}
		return nil, fmt.Errorf("lookup failed: %w", err)
	}

	resolvedMB := firstNonEmpty(input.NormalizeMB(res.Search.MB), normMB)
	resolvedName := firstNonEmpty(res.Search.ResolvedName, res.Search.FullName, query)
	if resolvedMB != "" && s.deps.Store != nil {
		now := time.Now().UTC()
		entry := domain.CachedCompany{
			MB:                  resolvedMB,
			Currency:            currency,
			InternalID:          res.Search.InternalID,
			CompanyURL:          res.Search.CompanyURL,
			ResolvedName:        resolvedName,
			SkraceniJSON:        marshalTableJSON(res.Skraceni),
			KompletniJSON:       marshalTableJSON(res.Kompletni),
			FinancialsFetchedAt: &now,
			UpdatedAt:           now,
		}
		if res.Network != nil {
			if encoded, err := json.Marshal(res.Network); err == nil {
				entry.NetworkJSON = string(encoded)
			}
			owners := res.Network.Owners
			if owners == nil {
				owners = []domain.Owner{}
			}
			if encoded, err := json.Marshal(owners); err == nil {
				entry.OwnershipJSON = string(encoded)
			}
			entry.OwnershipFetchedAt = &now
		}
		if err := s.deps.Store.UpsertCachedCompany(ctx, &entry); err != nil {
			s.logger.WarnContext(ctx, "upsert cache from lookup failed", "mb", resolvedMB, "error", err)
		}
	}

	return buildResolvedLookup(
		query,
		currency,
		resolvedMB,
		res.Search.PIB,
		resolvedName,
		res.Search.FullName,
		res.Search.CompanyURL,
		time.Now().Local().Format("2006-01-02 15:04"),
		false,
		res.Warnings,
		res.Skraceni,
		res.Kompletni,
		res.Network,
	), nil
}

func buildResolvedLookup(
	query, currency, mb, pib, resolvedName, fullName, companyURL, fetchedAt string,
	fromCache bool,
	warnings []string,
	skraceni, kompletni domain.FinancialTable,
	network *domain.NetworkData,
) *resolvedLookup {
	merged := scraper.MergeFinancialTables(skraceni, kompletni)
	years := collectTableYears(merged)

	var netData domain.NetworkData
	if network != nil {
		netData = *network
	}

	analyticsVM := views.LookupAnalyticsVM{}
	if len(years) >= 2 && len(merged) > 0 {
		derived := analytics.Compute(merged, years)
		analyticsVM = views.LookupAnalyticsVM{
			Available:       true,
			RevenueCAGR:     views.FormatPercentPtr(derived.RevenueCAGR),
			EBITDACAGR:      views.FormatPercentPtr(derived.EBITDACAGR),
			AvgRevenue:      views.FormatFloatPtr(derived.AvgRevenue, 2),
			AvgEBITDA:       views.FormatFloatPtr(derived.AvgEBITDA, 2),
			AvgEBITDAMargin: views.FormatPercentPtr(derived.AvgEBITDAMargin),
			AvgEmployees:    views.FormatFloatPtr(derived.AvgEmployees, 1),
			LatestRevYoY:    views.FormatPercentPtr(derived.LatestYoY["Poslovni prihodi"]),
			LatestEBITDAYoY: views.FormatPercentPtr(derived.LatestYoY["EBITDA"]),
			AnomalyFlags:    derived.AnomalyFlags,
		}
	}

	formattedWarnings := make([]string, 0, len(warnings))
	for _, w := range warnings {
		if formatted := domain.FormatIssueReason(w); formatted != "" {
			formattedWarnings = append(formattedWarnings, formatted)
		}
	}

	return &resolvedLookup{
		Result: views.LookupResultProps{
			Query:           query,
			Currency:        currency,
			ResolvedName:    resolvedName,
			FullName:        fullName,
			MB:              mb,
			PIB:             pib,
			CompanyURL:      companyURL,
			FromCache:       fromCache,
			FetchedAt:       fetchedAt,
			Warnings:        formattedWarnings,
			Years:           years,
			SkraceniGroups:  groupFinancialTable(skraceni, years, domain.SourceSkraceni),
			KompletniGroups: groupFinancialTable(kompletni, years, domain.SourceKompletni2021),
			Network:         netData,
			Analytics:       analyticsVM,
		},
		Merged:   merged,
		Years:    years,
		Network:  network,
		MB:       mb,
		Name:     resolvedName,
		Currency: currency,
	}
}

func groupFinancialTable(table domain.FinancialTable, years []int, preferredSource domain.MetricSource) []views.LookupGroupSection {
	if len(table) == 0 {
		return nil
	}

	seenKeys := make(map[string]bool, len(table))
	sectionsByGroup := make(map[string][]views.LookupMetricRow)

	for _, def := range domain.AllMetrics() {
		if def.Source == domain.SourceNetwork {
			continue
		}
		if preferredSource == domain.SourceSkraceni && def.Source != domain.SourceSkraceni {
			continue
		}
		byYear, exists := table[def.Key]
		if !exists {
			continue
		}
		seenKeys[def.Key] = true
		vals := make(map[int]string, len(years))
		for _, yr := range years {
			if mv, ok := byYear[yr]; ok {
				vals[yr] = views.FormatMetricDisplay(mv, def.ValueFormat)
			}
		}
		groupName := string(def.Group)
		sectionsByGroup[groupName] = append(sectionsByGroup[groupName], views.LookupMetricRow{
			Key:          def.Key,
			EnglishName:  def.EnglishName,
			Tooltip:      def.Tooltip,
			ValuesByYear: vals,
		})
	}

	var extraRows []views.LookupMetricRow
	extraKeys := make([]string, 0)
	for key := range table {
		if !seenKeys[key] {
			extraKeys = append(extraKeys, key)
		}
	}
	sort.Strings(extraKeys)
	for _, key := range extraKeys {
		byYear := table[key]
		vals := make(map[int]string, len(years))
		for _, yr := range years {
			if mv, ok := byYear[yr]; ok {
				vals[yr] = views.FormatMetricDisplay(mv, "")
			}
		}
		extraRows = append(extraRows, views.LookupMetricRow{
			Key:          key,
			ValuesByYear: vals,
		})
	}

	var out []views.LookupGroupSection
	for _, grp := range domain.GroupOrder() {
		if grp == domain.GroupOwnershipGovernance {
			continue
		}
		rows := sectionsByGroup[string(grp)]
		if len(rows) > 0 {
			out = append(out, views.LookupGroupSection{
				GroupName: string(grp),
				Rows:      rows,
			})
		}
	}
	if len(extraRows) > 0 {
		out = append(out, views.LookupGroupSection{
			GroupName: "Additional Reported Lines",
			Rows:      extraRows,
		})
	}
	return out
}

func collectTableYears(table domain.FinancialTable) []int {
	yearSet := make(map[int]bool)
	for _, byYear := range table {
		for yr := range byYear {
			if yr > 1990 {
				yearSet[yr] = true
			}
		}
	}
	years := make([]int, 0, len(yearSet))
	for yr := range yearSet {
		years = append(years, yr)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(years)))
	return years
}

func normalizeLookupMB(query string) string {
	norm := input.NormalizeMB(query)
	if len(norm) < 6 || len(norm) > 8 {
		return ""
	}
	for _, r := range norm {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return norm
}

func marshalTableJSON(table domain.FinancialTable) string {
	if len(table) == 0 {
		return "{}"
	}
	encoded, err := json.Marshal(table)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}
