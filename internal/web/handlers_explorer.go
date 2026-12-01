package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/dusaan-m/scoring-scraper/internal/analytics"
	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/dusaan-m/scoring-scraper/internal/scraper"
	"github.com/dusaan-m/scoring-scraper/internal/store"
	"github.com/dusaan-m/scoring-scraper/internal/web/views"
	"github.com/go-chi/chi/v5"
)

const explorerPageSize = 50

type explorerSortRow struct {
	row        views.ExplorerRow
	sortNums   []float64
	hasSortNum []bool
}

func (s *server) handleJobExplorerGet(w http.ResponseWriter, r *http.Request) {
	session, ok := SessionFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	jobID := chi.URLParam(r, "id")
	job, err := s.deps.Store.GetJob(r.Context(), jobID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if !RequireOwner(w, session, job.OwnerUsername) {
		return
	}

	items, err := s.deps.Store.GetJobItems(r.Context(), job.ID)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	yearsDesc := append([]int(nil), job.SelectedYears...)
	sort.Sort(sort.Reverse(sort.IntSlice(yearsDesc)))
	yearOptions := make([]string, 0, len(yearsDesc))
	for _, y := range yearsDesc {
		yearOptions = append(yearOptions, strconv.Itoa(y))
	}
	analyticsAvailable := job.IncludeDerived && len(yearsDesc) >= 2

	selectedYear := strings.TrimSpace(r.URL.Query().Get("year"))
	if selectedYear == "analytics" && !analyticsAvailable {
		selectedYear = ""
	}
	if selectedYear == "" {
		if len(yearOptions) > 0 {
			selectedYear = yearOptions[0]
		} else if analyticsAvailable {
			selectedYear = "analytics"
		}
	}
	activeYearInt, _ := strconv.Atoi(selectedYear)

	query := strings.TrimSpace(r.URL.Query().Get("q"))
	lowerQ := strings.ToLower(query)
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	sortBy := strings.TrimSpace(r.URL.Query().Get("sort"))
	sortDir := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("dir")))
	if sortDir != "desc" {
		sortDir = "asc"
	}
	page := 1
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 0 {
		page = p
	}

	var counts views.ExplorerStatusCounts
	counts.All = len(items)
	for _, it := range items {
		switch it.Status {
		case domain.JobItemStatusSuccess:
			counts.Success++
		case domain.JobItemStatusNoData:
			counts.NoData++
		case domain.JobItemStatusFailed:
			counts.Failed++
		case domain.JobItemStatusPending:
			counts.Pending++
		}
	}

	columns := buildExplorerColumns(job, selectedYear)
	sortRows := make([]explorerSortRow, 0, len(items))

	for _, it := range items {
		if statusFilter != "" && string(it.Status) != statusFilter {
			continue
		}
		displayName := firstNonEmpty(it.ResolvedName, it.Naziv)
		if lowerQ != "" {
			if !strings.Contains(strings.ToLower(it.MB), lowerQ) &&
				!strings.Contains(strings.ToLower(displayName), lowerQ) &&
				!strings.Contains(strings.ToLower(it.Naziv), lowerQ) {
				continue
			}
		}

		financials, network := decodeExplorerItem(it)
		var values []string
		var sortNums []float64
		var hasNum []bool
		var anomalyFlags []string

		if selectedYear == "analytics" {
			derived := analytics.Compute(financials, job.SelectedYears)
			anomalyFlags = derived.AnomalyFlags
			values, sortNums, hasNum = buildAnalyticsCells(derived, network)
		} else {
			values, sortNums, hasNum = buildYearCells(it, financials, network, columns, activeYearInt)
		}

		errText := combineItemErrors(it)
		sortRows = append(sortRows, explorerSortRow{
			row: views.ExplorerRow{
				RowIndex:     it.RowIndex,
				MB:           it.MB,
				Naziv:        displayName,
				Status:       it.Status,
				FromCache:    it.FromCache,
				Values:       values,
				AnomalyFlags: anomalyFlags,
				Errors:       errText,
			},
			sortNums:   sortNums,
			hasSortNum: hasNum,
		})
	}

	sortExplorerRows(sortRows, columns, sortBy, sortDir)

	totalMatches := len(sortRows)
	totalPages := (totalMatches + explorerPageSize - 1) / explorerPageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * explorerPageSize
	end := min(start+explorerPageSize, totalMatches)

	pagedRows := make([]views.ExplorerRow, 0, max(0, end-start))
	if start < totalMatches {
		for _, entry := range sortRows[start:end] {
			pagedRows = append(pagedRows, entry.row)
		}
	}

	renderTempl(w, r, http.StatusOK, views.ExplorerPartial(views.ExplorerProps{
		JobID:              job.ID,
		Currency:           job.Currency,
		Query:              query,
		StatusFilter:       statusFilter,
		SelectedYear:       selectedYear,
		YearOptions:        yearOptions,
		AnalyticsAvailable: analyticsAvailable,
		SortBy:             sortBy,
		SortDir:            sortDir,
		Page:               page,
		TotalPages:         totalPages,
		TotalMatches:       totalMatches,
		Counts:             counts,
		Columns:            columns,
		Rows:               pagedRows,
	}))
}

func buildExplorerColumns(job *domain.Job, selectedYear string) []views.ExplorerColumn {
	if selectedYear == "analytics" {
		return []views.ExplorerColumn{
			{Key: "rev_cagr", Label: "Revenue CAGR %", SortKey: "analytics:0", Numeric: true},
			{Key: "ebitda_cagr", Label: "EBITDA CAGR %", SortKey: "analytics:1", Numeric: true},
			{Key: "avg_rev", Label: "Avg Revenue", SortKey: "analytics:2", Numeric: true},
			{Key: "avg_ebitda", Label: "Avg EBITDA", SortKey: "analytics:3", Numeric: true},
			{Key: "avg_margin", Label: "Avg EBITDA Margin %", SortKey: "analytics:4", Numeric: true},
			{Key: "avg_emp", Label: "Avg Employees", SortKey: "analytics:5", Numeric: true},
			{Key: "rev_yoy", Label: "Latest Rev YoY %", SortKey: "analytics:6", Numeric: true},
			{Key: "ebitda_yoy", Label: "Latest EBITDA YoY %", SortKey: "analytics:7", Numeric: true},
			{Key: "ownership", Label: "Ownership", SortKey: "analytics:8", Numeric: false},
		}
	}

	ordered := orderCatalogCategories(job.SelectedCategories)
	cols := make([]views.ExplorerColumn, 0, len(ordered))
	for idx, key := range ordered {
		col := views.ExplorerColumn{
			Key:     key,
			Label:   key,
			SortKey: fmt.Sprintf("col:%d", idx),
			Numeric: false,
		}
		if def, ok := domain.LookupMetric(key); ok {
			col.Tooltip = def.EnglishName + " — " + def.Tooltip
			switch def.ValueFormat {
			case domain.FormatCurrency, domain.FormatPercent, domain.FormatRatio, domain.FormatInteger:
				col.Numeric = true
			}
		}
		cols = append(cols, col)
	}
	return cols
}

func orderCatalogCategories(selected []string) []string {
	selectedSet := make(map[string]bool, len(selected))
	for _, cat := range selected {
		selectedSet[cat] = true
	}
	ordered := make([]string, 0, len(selected))
	for _, m := range domain.AllMetrics() {
		if m.Source == domain.SourceNetwork {
			continue
		}
		if selectedSet[m.Key] {
			ordered = append(ordered, m.Key)
			delete(selectedSet, m.Key)
		}
	}
	for _, cat := range selected {
		if !selectedSet[cat] || cat == "Ownership" || cat == "Directors" || cat == "Related Entities" {
			continue
		}
		ordered = append(ordered, cat)
		delete(selectedSet, cat)
	}
	for _, netCat := range []string{"Ownership", "Directors", "Related Entities"} {
		if selectedSet[netCat] {
			ordered = append(ordered, netCat)
		}
	}
	return ordered
}

func buildAnalyticsCells(derived analytics.DerivedMetrics, network domain.NetworkData) ([]string, []float64, []bool) {
	ptrs := []*float64{
		derived.RevenueCAGR,
		derived.EBITDACAGR,
		derived.AvgRevenue,
		derived.AvgEBITDA,
		derived.AvgEBITDAMargin,
		derived.AvgEmployees,
		derived.LatestYoY["Poslovni prihodi"],
		derived.LatestYoY["EBITDA"],
	}
	isPct := []bool{true, true, false, false, true, false, true, true}
	decimals := []int{1, 1, 2, 2, 1, 1, 1, 1}

	values := make([]string, 9)
	sortNums := make([]float64, 9)
	hasNum := make([]bool, 9)

	for i, ptr := range ptrs {
		if ptr != nil && !math.IsNaN(*ptr) && !math.IsInf(*ptr, 0) {
			sortNums[i] = *ptr
			hasNum[i] = true
			if isPct[i] {
				values[i] = views.FormatPercentPtr(ptr)
			} else {
				values[i] = views.FormatFloatPtr(ptr, decimals[i])
			}
		} else {
			values[i] = "-"
		}
	}
	values[8] = scraper.FormatOwnership(network.Owners)
	if values[8] == "" {
		values[8] = "-"
	}
	return values, sortNums, hasNum
}

func buildYearCells(
	item domain.JobItem,
	financials domain.FinancialTable,
	network domain.NetworkData,
	columns []views.ExplorerColumn,
	year int,
) ([]string, []float64, []bool) {
	values := make([]string, len(columns))
	sortNums := make([]float64, len(columns))
	hasNum := make([]bool, len(columns))

	for i, col := range columns {
		if item.Status == domain.JobItemStatusFailed {
			continue
		}
		switch col.Key {
		case "Ownership":
			values[i] = scraper.FormatOwnership(network.Owners)
			continue
		case "Directors":
			values[i] = strings.Join(network.Directors, "; ")
			continue
		case "Related Entities":
			values[i] = strings.Join(network.RelatedEntities, "; ")
			continue
		}
		if item.Status == domain.JobItemStatusNoData || year == 0 {
			continue
		}
		byYear, ok := financials[col.Key]
		if !ok {
			continue
		}
		mv, ok := byYear[year]
		if !ok {
			continue
		}
		var format domain.ValueFormat
		if def, known := domain.LookupMetric(col.Key); known {
			format = def.ValueFormat
		}
		values[i] = views.FormatMetricDisplay(mv, format)
		if mv.Numeric != nil && !math.IsNaN(*mv.Numeric) && !math.IsInf(*mv.Numeric, 0) {
			sortNums[i] = *mv.Numeric
			hasNum[i] = true
		} else if parsed, ok := scraper.ParseSerbianNumber(mv.Raw); ok && parsed != nil {
			sortNums[i] = *parsed
			hasNum[i] = true
		}
	}
	return values, sortNums, hasNum
}

func sortExplorerRows(rows []explorerSortRow, columns []views.ExplorerColumn, sortBy, sortDir string) {
	if sortBy == "" || sortBy == "row" {
		sort.SliceStable(rows, func(i, j int) bool {
			if sortDir == "desc" {
				return rows[i].row.RowIndex > rows[j].row.RowIndex
			}
			return rows[i].row.RowIndex < rows[j].row.RowIndex
		})
		return
	}

	colIdx := -1
	for i, col := range columns {
		if col.SortKey == sortBy {
			colIdx = i
			break
		}
	}

	sort.SliceStable(rows, func(i, j int) bool {
		if colIdx >= 0 {
			leftHas := colIdx < len(rows[i].hasSortNum) && rows[i].hasSortNum[colIdx]
			rightHas := colIdx < len(rows[j].hasSortNum) && rows[j].hasSortNum[colIdx]
			if leftHas && rightHas {
				lv, rv := rows[i].sortNums[colIdx], rows[j].sortNums[colIdx]
				if lv != rv {
					if sortDir == "desc" {
						return lv > rv
					}
					return lv < rv
				}
			} else if leftHas != rightHas {
				return leftHas
			}
			ls := strings.ToLower(strings.TrimSpace(rows[i].row.Values[colIdx]))
			rs := strings.ToLower(strings.TrimSpace(rows[j].row.Values[colIdx]))
			if ls != rs {
				if sortDir == "desc" {
					return ls > rs
				}
				return ls < rs
			}
			return rows[i].row.RowIndex < rows[j].row.RowIndex
		}

		var lv, rv string
		switch sortBy {
		case "mb":
			lv, rv = rows[i].row.MB, rows[j].row.MB
		case "naziv":
			lv, rv = strings.ToLower(rows[i].row.Naziv), strings.ToLower(rows[j].row.Naziv)
		case "status":
			lv, rv = string(rows[i].row.Status), string(rows[j].row.Status)
		}
		if lv != rv {
			if sortDir == "desc" {
				return lv > rv
			}
			return lv < rv
		}
		return rows[i].row.RowIndex < rows[j].row.RowIndex
	})
}

func decodeExplorerItem(item domain.JobItem) (domain.FinancialTable, domain.NetworkData) {
	financials := make(domain.FinancialTable)
	if strings.TrimSpace(item.FinancialsJSON) != "" {
		_ = json.Unmarshal([]byte(item.FinancialsJSON), &financials)
	}
	var network domain.NetworkData
	if strings.TrimSpace(item.NetworkJSON) != "" {
		_ = json.Unmarshal([]byte(item.NetworkJSON), &network)
	}
	if len(network.Owners) == 0 && strings.TrimSpace(item.OwnershipJSON) != "" {
		_ = json.Unmarshal([]byte(item.OwnershipJSON), &network.Owners)
	}
	return financials, network
}

func combineItemErrors(item domain.JobItem) string {
	return domain.FormatItemIssues(item.ErrorMessage, item.Warnings)
}
