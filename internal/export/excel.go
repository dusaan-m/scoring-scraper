package export

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dusaan-m/scoring-scraper/internal/analytics"
	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/xuri/excelize/v2"
)

const (
	summarySheetName   = "Summary & Errors"
	analyticsSheetName = "Analytics"
)

type workbookStyles struct {
	header          int
	text            int
	currency        int
	percent         int
	ratio           int
	integer         int
	employeeAverage int
	wrapText        int
}

func BuildWorkbook(job domain.Job, items []domain.JobItem, generatedAt time.Time) (*excelize.File, error) {
	workbook := excelize.NewFile()
	if err := workbook.SetSheetName("Sheet1", summarySheetName); err != nil {
		_ = workbook.Close()
		return nil, fmt.Errorf("name summary worksheet: %w", err)
	}

	styles, err := newWorkbookStyles(workbook)
	if err != nil {
		_ = workbook.Close()
		return nil, err
	}
	years := uniqueYears(job.SelectedYears)

	if err := writeSummarySheet(workbook, job, items, generatedAt, styles); err != nil {
		_ = workbook.Close()
		return nil, err
	}

	if job.IncludeDerived && len(years) >= 2 {
		if _, err := workbook.NewSheet(analyticsSheetName); err != nil {
			_ = workbook.Close()
			return nil, fmt.Errorf("create analytics worksheet: %w", err)
		}
		if err := writeAnalyticsSheet(workbook, job, items, styles); err != nil {
			_ = workbook.Close()
			return nil, err
		}
	}

	categories := orderedCategories(job.SelectedCategories)
	for _, year := range years {
		sheetName := strconv.Itoa(year)
		if _, err := workbook.NewSheet(sheetName); err != nil {
			_ = workbook.Close()
			return nil, fmt.Errorf("create %s worksheet: %w", sheetName, err)
		}
		if err := writeYearSheet(workbook, sheetName, job, items, categories, year, styles); err != nil {
			_ = workbook.Close()
			return nil, err
		}
	}

	return workbook, nil
}

func WriteWorkbook(w io.Writer, job domain.Job, items []domain.JobItem, generatedAt time.Time) error {
	workbook, err := BuildWorkbook(job, items, generatedAt)
	if err != nil {
		return err
	}
	defer func() { _ = workbook.Close() }()
	if err := workbook.Write(w); err != nil {
		return fmt.Errorf("write workbook: %w", err)
	}
	return nil
}

func ExportToFile(path string, job domain.Job, items []domain.JobItem, generatedAt time.Time) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("export workbook: path is empty")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create export directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary workbook: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if err := WriteWorkbook(tmp, job, items, generatedAt); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temporary workbook: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary workbook: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace workbook: %w", err)
	}
	return nil
}

func ExportSingleCompany(
	w io.Writer,
	currency, mb, companyName string,
	years []int,
	categories []string,
	financials domain.FinancialTable,
	network *domain.NetworkData,
	includeDerived bool,
) error {
	financialsJSON, err := json.Marshal(financials)
	if err != nil {
		return fmt.Errorf("marshal company financials: %w", err)
	}
	item := domain.JobItem{
		RowIndex:       0,
		MB:             mb,
		Naziv:          companyName,
		ResolvedName:   companyName,
		Status:         domain.JobItemStatusSuccess,
		FinancialsJSON: string(financialsJSON),
	}
	if network != nil {
		networkJSON, err := json.Marshal(network)
		if err != nil {
			return fmt.Errorf("marshal company network data: %w", err)
		}
		item.NetworkJSON = string(networkJSON)
	}
	job := domain.Job{
		Currency:           currency,
		SelectedYears:      years,
		SelectedCategories: categories,
		IncludeDerived:     includeDerived,
		TotalRows:          1,
		UniqueCompanies:    1,
		ProcessedCount:     1,
		SuccessCount:       1,
	}
	return WriteWorkbook(w, job, []domain.JobItem{item}, time.Now())
}

func newWorkbookStyles(workbook *excelize.File) (workbookStyles, error) {
	header, err := workbook.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Bold: true},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"D9E2F3"}},
		Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "center", WrapText: true},
	})
	if err != nil {
		return workbookStyles{}, fmt.Errorf("create header style: %w", err)
	}
	text, err := workbook.NewStyle(&excelize.Style{NumFmt: 49})
	if err != nil {
		return workbookStyles{}, fmt.Errorf("create text style: %w", err)
	}
	currency, err := workbook.NewStyle(&excelize.Style{CustomNumFmt: stringPointer("#,##0.00")})
	if err != nil {
		return workbookStyles{}, fmt.Errorf("create currency style: %w", err)
	}
	percent, err := workbook.NewStyle(&excelize.Style{CustomNumFmt: stringPointer("0.0%")})
	if err != nil {
		return workbookStyles{}, fmt.Errorf("create percent style: %w", err)
	}
	ratio, err := workbook.NewStyle(&excelize.Style{CustomNumFmt: stringPointer("0.00")})
	if err != nil {
		return workbookStyles{}, fmt.Errorf("create ratio style: %w", err)
	}
	integer, err := workbook.NewStyle(&excelize.Style{CustomNumFmt: stringPointer("#,##0")})
	if err != nil {
		return workbookStyles{}, fmt.Errorf("create integer style: %w", err)
	}
	employeeAverage, err := workbook.NewStyle(&excelize.Style{CustomNumFmt: stringPointer("#,##0.0")})
	if err != nil {
		return workbookStyles{}, fmt.Errorf("create employee average style: %w", err)
	}
	wrapText, err := workbook.NewStyle(&excelize.Style{Alignment: &excelize.Alignment{WrapText: true, Vertical: "top"}})
	if err != nil {
		return workbookStyles{}, fmt.Errorf("create wrapped text style: %w", err)
	}
	return workbookStyles{
		header: header, text: text, currency: currency, percent: percent,
		ratio: ratio, integer: integer, employeeAverage: employeeAverage, wrapText: wrapText,
	}, nil
}

func writeSummarySheet(
	workbook *excelize.File,
	job domain.Job,
	items []domain.JobItem,
	generatedAt time.Time,
	styles workbookStyles,
) error {
	const sheet = summarySheetName
	years := uniqueYears(job.SelectedYears)
	yearLabels := make([]string, len(years))
	for i, year := range years {
		yearLabels[i] = strconv.Itoa(year)
	}
	liveFetches := job.ProcessedCount - job.CacheHitCount
	if liveFetches < 0 {
		liveFetches = 0
	}

	metadata := [][2]any{
		{"Job ID", job.ID},
		{"Source File", job.SourceFilename},
		{"Currency", job.Currency},
		{"Selected Years", strings.Join(yearLabels, ", ")},
		{"Generated At", generatedAt.UTC().Format(time.RFC3339)},
		{"Cache Hits", job.CacheHitCount},
		{"Live Fetches", liveFetches},
	}
	if err := setCell(workbook, sheet, "A1", "Summary & Errors"); err != nil {
		return err
	}
	if err := setCell(workbook, sheet, "A3", "Metadata"); err != nil {
		return err
	}
	for i, row := range metadata {
		if err := setCell(workbook, sheet, fmt.Sprintf("A%d", i+4), row[0]); err != nil {
			return err
		}
		if err := setCell(workbook, sheet, fmt.Sprintf("B%d", i+4), row[1]); err != nil {
			return err
		}
	}

	counts := [][2]any{
		{"Total Rows", job.TotalRows},
		{"Unique Companies", job.UniqueCompanies},
		{"Succeeded", job.SuccessCount},
		{"No Financial Data", job.NoDataCount},
		{"Failed", job.FailedCount},
	}
	if err := setCell(workbook, sheet, "A12", "Counts"); err != nil {
		return err
	}
	for i, row := range counts {
		if err := setCell(workbook, sheet, fmt.Sprintf("A%d", i+13), row[0]); err != nil {
			return err
		}
		if err := setCell(workbook, sheet, fmt.Sprintf("B%d", i+13), row[1]); err != nil {
			return err
		}
	}

	if err := setCell(workbook, sheet, "A20", "Failed / No-Data Companies"); err != nil {
		return err
	}
	headers := []string{"MB", "Naziv", "Status", "Error Reason"}
	if err := writeHeader(workbook, sheet, headers, 21, styles.header); err != nil {
		return err
	}
	row := 22
	for _, item := range sortedItems(items) {
		if item.Status != domain.JobItemStatusFailed && item.Status != domain.JobItemStatusNoData {
			continue
		}
		values := []any{item.MB, displayName(item), displayStatus(item.Status), combinedErrors(item)}
		for col, value := range values {
			cell, err := excelize.CoordinatesToCellName(col+1, row)
			if err != nil {
				return fmt.Errorf("failed/no-data table cell: %w", err)
			}
			if err := setCell(workbook, sheet, cell, value); err != nil {
				return err
			}
		}
		mbCell, _ := excelize.CoordinatesToCellName(1, row)
		if err := workbook.SetCellStyle(sheet, mbCell, mbCell, styles.text); err != nil {
			return fmt.Errorf("style failed/no-data MB: %w", err)
		}
		row++
	}
	if err := autofitColumns(workbook, sheet, headers, 1, 45); err != nil {
		return err
	}
	if err := workbook.SetColWidth(sheet, "A", "A", 18); err != nil {
		return fmt.Errorf("set summary MB width: %w", err)
	}
	return nil
}

func writeAnalyticsSheet(workbook *excelize.File, job domain.Job, items []domain.JobItem, styles workbookStyles) error {
	const sheet = analyticsSheetName
	headers := []string{"MB", "Naziv"}
	if job.EnrichOriginal {
		headers = append(headers, originalHeaders(job.OriginalHeaders)...)
	}
	headers = append(headers,
		"Revenue CAGR %", "EBITDA CAGR %", "Avg Revenue", "Avg EBITDA", "Avg EBITDA Margin %",
		"Avg Employees", "Latest Revenue YoY %", "Latest EBITDA YoY %", "Latest Net Income YoY %",
		"Latest Employees YoY %", "Anomaly Flags", "Ownership",
	)
	if err := writeHeader(workbook, sheet, headers, 1, styles.header); err != nil {
		return err
	}

	sorted := sortedItems(items)
	for i, item := range sorted {
		row := i + 2
		financials, network, err := decodeItemData(item)
		if err != nil {
			return err
		}
		derived := analytics.Compute(financials, job.SelectedYears)
		values := []any{item.MB, displayName(item)}
		for _, header := range headers[2 : len(headers)-12] {
			values = append(values, originalValue(item, header))
		}
		values = append(values,
			floatValue(derived.RevenueCAGR), floatValue(derived.EBITDACAGR),
			floatValue(derived.AvgRevenue), floatValue(derived.AvgEBITDA),
			floatValue(derived.AvgEBITDAMargin), floatValue(derived.AvgEmployees),
			floatValue(derived.LatestYoY["Poslovni prihodi"]), floatValue(derived.LatestYoY["EBITDA"]),
			floatValue(derived.LatestYoY["Neto rezultat"]), floatValue(derived.LatestYoY["Broj zaposlenih"]),
			strings.Join(derived.AnomalyFlags, "; "), formatOwners(network.Owners),
		)
		for col, value := range values {
			cell, err := excelize.CoordinatesToCellName(col+1, row)
			if err != nil {
				return fmt.Errorf("analytics cell: %w", err)
			}
			if value == nil {
				continue
			}
			if err := setCell(workbook, sheet, cell, value); err != nil {
				return err
			}
		}
	}

	textColumns := map[string]bool{"Anomaly Flags": true, "Ownership": true}
	if err := formatColumns(workbook, sheet, headers, map[string]int{
		"Revenue CAGR %": styles.percent, "EBITDA CAGR %": styles.percent,
		"Avg Revenue": styles.currency, "Avg EBITDA": styles.currency,
		"Avg EBITDA Margin %": styles.percent, "Avg Employees": styles.employeeAverage,
		"Latest Revenue YoY %": styles.percent, "Latest EBITDA YoY %": styles.percent,
		"Latest Net Income YoY %": styles.percent, "Latest Employees YoY %": styles.percent,
	}, textColumns, styles.wrapText); err != nil {
		return err
	}
	return polishDataSheet(workbook, sheet, headers, sorted, styles, 45)
}

func writeYearSheet(
	workbook *excelize.File,
	sheet string,
	job domain.Job,
	items []domain.JobItem,
	categories []string,
	year int,
	styles workbookStyles,
) error {
	headers := []string{"MB", "Naziv"}
	if job.EnrichOriginal {
		headers = append(headers, originalHeaders(job.OriginalHeaders)...)
	}
	headers = append(headers, categories...)
	headers = append(headers, "Status", "Errors/Warnings")
	if err := writeHeader(workbook, sheet, headers, 1, styles.header); err != nil {
		return err
	}

	sorted := sortedItems(items)
	for i, item := range sorted {
		row := i + 2
		financials, network, err := decodeItemData(item)
		if err != nil {
			return err
		}
		values := []any{item.MB, displayName(item)}
		for _, header := range originalHeadersIfEnriched(job) {
			values = append(values, originalValue(item, header))
		}
		for _, category := range categories {
			value, err := categoryValue(item, financials, network, category, year)
			if err != nil {
				return fmt.Errorf("row %d category %q: %w", item.RowIndex, category, err)
			}
			values = append(values, value)
		}
		values = append(values, displayStatus(item.Status), combinedErrors(item))

		for col, value := range values {
			if value == nil {
				continue
			}
			cell, err := excelize.CoordinatesToCellName(col+1, row)
			if err != nil {
				return fmt.Errorf("%s cell: %w", sheet, err)
			}
			if err := setCell(workbook, sheet, cell, value); err != nil {
				return err
			}
		}
	}

	valueStyles := make(map[string]int, len(categories))
	wrapColumns := map[string]bool{
		"Ownership": true, "Directors": true, "Related Entities": true, "Errors/Warnings": true,
	}
	for _, category := range categories {
		if category == "Ownership" || category == "Directors" || category == "Related Entities" {
			continue
		}
		if metric, ok := domain.LookupMetric(category); ok {
			if style, ok := styleForFormat(styles, metric.ValueFormat); ok {
				valueStyles[category] = style
			}
		}
	}
	if err := formatColumns(workbook, sheet, headers, valueStyles, wrapColumns, styles.wrapText); err != nil {
		return err
	}

	return polishDataSheet(workbook, sheet, headers, sorted, styles, 45)
}

func categoryValue(
	item domain.JobItem,
	financials domain.FinancialTable,
	network domain.NetworkData,
	category string,
	year int,
) (any, error) {
	if item.Status == domain.JobItemStatusFailed {
		return nil, nil
	}
	switch category {
	case "Ownership":
		return formatOwners(network.Owners), nil
	case "Directors":
		return strings.Join(network.Directors, "; "), nil
	case "Related Entities":
		return strings.Join(network.RelatedEntities, "; "), nil
	}
	if item.Status == domain.JobItemStatusNoData {
		return nil, nil
	}
	byYear, ok := financials[category]
	if !ok {
		return nil, nil
	}
	value, ok := byYear[year]
	if !ok {
		return nil, nil
	}
	metric, known := domain.LookupMetric(category)
	target := domain.ValueFormat("")
	if known {
		target = metric.ValueFormat
	}
	resolved, _, numeric := ExcelCellValue(value.Raw, value.Numeric, target)
	if !numeric {
		if resolved == nil {
			return nil, nil
		}
		return resolved, nil
	}
	if number, ok := resolved.(float64); ok && (math.IsNaN(number) || math.IsInf(number, 0)) {
		return nil, nil
	}
	return resolved, nil
}

func decodeItemData(item domain.JobItem) (domain.FinancialTable, domain.NetworkData, error) {
	financials := make(domain.FinancialTable)
	if strings.TrimSpace(item.FinancialsJSON) != "" {
		if err := json.Unmarshal([]byte(item.FinancialsJSON), &financials); err != nil {
			return nil, domain.NetworkData{}, fmt.Errorf("decode financial data for row %d: %w", item.RowIndex, err)
		}
		if financials == nil {
			financials = make(domain.FinancialTable)
		}
	}
	network, err := decodeNetwork(item)
	if err != nil {
		return nil, domain.NetworkData{}, err
	}
	return financials, network, nil
}

func decodeNetwork(item domain.JobItem) (domain.NetworkData, error) {
	var network domain.NetworkData
	if strings.TrimSpace(item.NetworkJSON) != "" {
		if err := json.Unmarshal([]byte(item.NetworkJSON), &network); err != nil {
			return domain.NetworkData{}, fmt.Errorf("decode network data for row %d: %w", item.RowIndex, err)
		}
	}
	if len(network.Owners) == 0 && strings.TrimSpace(item.OwnershipJSON) != "" {
		if err := json.Unmarshal([]byte(item.OwnershipJSON), &network.Owners); err != nil {
			return domain.NetworkData{}, fmt.Errorf("decode ownership data for row %d: %w", item.RowIndex, err)
		}
	}
	return network, nil
}

func writeHeader(workbook *excelize.File, sheet string, headers []string, row, style int) error {
	for col, header := range headers {
		cell, err := excelize.CoordinatesToCellName(col+1, row)
		if err != nil {
			return fmt.Errorf("header cell: %w", err)
		}
		if err := setCell(workbook, sheet, cell, header); err != nil {
			return err
		}
	}
	first, _ := excelize.CoordinatesToCellName(1, row)
	last, _ := excelize.CoordinatesToCellName(len(headers), row)
	if err := workbook.SetCellStyle(sheet, first, last, style); err != nil {
		return fmt.Errorf("style %s header: %w", sheet, err)
	}
	return workbook.SetRowHeight(sheet, row, 30)
}

func polishDataSheet(
	workbook *excelize.File,
	sheet string,
	headers []string,
	items []domain.JobItem,
	styles workbookStyles,
	maxWidth float64,
) error {
	lastRow := len(items) + 1
	if lastRow < 2 {
		lastRow = 2
	}
	lastColumn, err := excelize.ColumnNumberToName(len(headers))
	if err != nil {
		return fmt.Errorf("last data column: %w", err)
	}
	if err := workbook.SetPanes(sheet, &excelize.Panes{
		Freeze: true, XSplit: 2, YSplit: 1, TopLeftCell: "C2",
	}); err != nil {
		return fmt.Errorf("freeze %s panes: %w", sheet, err)
	}
	if err := workbook.AutoFilter(sheet, fmt.Sprintf("A1:%s%d", lastColumn, lastRow), []excelize.AutoFilterOptions{}); err != nil {
		return fmt.Errorf("filter %s data: %w", sheet, err)
	}
	if err := autofitColumns(workbook, sheet, headers, 10, maxWidth); err != nil {
		return err
	}
	for col, header := range headers {
		if header == "MB" && col == 0 {
			cell, _ := excelize.ColumnNumberToName(col + 1)
			if err := workbook.SetColStyle(sheet, cell, styles.text); err != nil {
				return fmt.Errorf("format MB column: %w", err)
			}
		}
	}
	firstHeader, _ := excelize.CoordinatesToCellName(1, 1)
	lastHeader, _ := excelize.CoordinatesToCellName(len(headers), 1)
	if err := workbook.SetCellStyle(sheet, firstHeader, lastHeader, styles.header); err != nil {
		return fmt.Errorf("restore %s header style: %w", sheet, err)
	}
	return nil
}

func formatColumns(
	workbook *excelize.File,
	sheet string,
	headers []string,
	columnStyles map[string]int,
	wrapColumns map[string]bool,
	wrapText int,
) error {
	for i, header := range headers {
		style, ok := columnStyles[header]
		if !ok {
			continue
		}
		column, err := excelize.ColumnNumberToName(i + 1)
		if err != nil {
			return fmt.Errorf("format %s column: %w", header, err)
		}
		if err := workbook.SetColStyle(sheet, column, style); err != nil {
			return fmt.Errorf("format %s column: %w", header, err)
		}
	}
	for i, header := range headers {
		if !wrapColumns[header] {
			continue
		}
		column, err := excelize.ColumnNumberToName(i + 1)
		if err != nil {
			return fmt.Errorf("wrap %s column: %w", header, err)
		}
		if err := workbook.SetColStyle(sheet, column, wrapText); err != nil {
			return fmt.Errorf("wrap %s column: %w", header, err)
		}
	}
	return nil
}

func autofitColumns(workbook *excelize.File, sheet string, headers []string, minWidth, maxWidth float64) error {
	widths := make([]int, len(headers))
	for i, header := range headers {
		widths[i] = utf8.RuneCountInString(header)
	}
	rows, err := workbook.GetRows(sheet)
	if err != nil {
		return fmt.Errorf("read %s for column sizing: %w", sheet, err)
	}
	for _, row := range rows {
		for i, value := range row {
			if i < len(widths) {
				if n := utf8.RuneCountInString(value); n > widths[i] {
					widths[i] = n
				}
			}
		}
	}
	for i, width := range widths {
		setWidth := float64(width + 2)
		if setWidth < minWidth {
			setWidth = minWidth
		}
		if setWidth > maxWidth {
			setWidth = maxWidth
		}
		column, err := excelize.ColumnNumberToName(i + 1)
		if err != nil {
			return fmt.Errorf("auto-fit column: %w", err)
		}
		if err := workbook.SetColWidth(sheet, column, column, setWidth); err != nil {
			return fmt.Errorf("set %s column width: %w", column, err)
		}
	}
	return nil
}

func orderedCategories(selected []string) []string {
	selectedSet := make(map[string]bool, len(selected))
	for _, category := range selected {
		selectedSet[category] = true
	}
	result := make([]string, 0, len(selected))
	for _, metric := range domain.AllMetrics() {
		if metric.Source == domain.SourceNetwork {
			continue
		}
		if selectedSet[metric.Key] {
			result = append(result, metric.Key)
			delete(selectedSet, metric.Key)
		}
	}
	for _, category := range selected {
		if !selectedSet[category] || isNetworkCategory(category) {
			continue
		}
		result = append(result, category)
		delete(selectedSet, category)
	}
	for _, category := range []string{"Ownership", "Directors", "Related Entities"} {
		for _, selectedCategory := range selected {
			if selectedCategory == category {
				result = append(result, category)
				break
			}
		}
	}
	return result
}

func uniqueYears(years []int) []int {
	result := append([]int(nil), years...)
	sort.Sort(sort.Reverse(sort.IntSlice(result)))
	if len(result) < 2 {
		return result
	}
	unique := result[:1]
	for _, year := range result[1:] {
		if year != unique[len(unique)-1] {
			unique = append(unique, year)
		}
	}
	return unique
}

func sortedItems(items []domain.JobItem) []domain.JobItem {
	result := append([]domain.JobItem(nil), items...)
	sort.SliceStable(result, func(i, j int) bool {
		return result[i].RowIndex < result[j].RowIndex
	})
	return result
}

func originalHeaders(headers []string) []string {
	result := make([]string, 0, len(headers))
	for _, header := range headers {
		normalized := strings.TrimSpace(header)
		if strings.EqualFold(normalized, "mb") || strings.EqualFold(normalized, "naziv") {
			continue
		}
		result = append(result, header)
	}
	return result
}

func originalHeadersIfEnriched(job domain.Job) []string {
	if !job.EnrichOriginal {
		return nil
	}
	return originalHeaders(job.OriginalHeaders)
}

func originalValue(item domain.JobItem, header string) string {
	return item.OriginalRow[header]
}

func floatValue(value *float64) any {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) {
		return nil
	}
	return *value
}

func displayName(item domain.JobItem) string {
	if item.ResolvedName != "" {
		return item.ResolvedName
	}
	return item.Naziv
}

func displayStatus(status domain.JobItemStatus) string {
	switch status {
	case domain.JobItemStatusSuccess:
		return "Success"
	case domain.JobItemStatusNoData:
		return "No Financial Data"
	case domain.JobItemStatusFailed:
		return "Failed"
	case domain.JobItemStatusPending:
		return "Pending"
	default:
		return "Pending"
	}
}

func combinedErrors(item domain.JobItem) string {
	parts := make([]string, 0, 1+len(item.Warnings))
	if strings.TrimSpace(item.ErrorMessage) != "" {
		parts = append(parts, strings.TrimSpace(item.ErrorMessage))
	}
	for _, warning := range item.Warnings {
		if warning = strings.TrimSpace(warning); warning != "" {
			parts = append(parts, warning)
		}
	}
	return strings.Join(parts, "; ")
}

func formatOwners(owners []domain.Owner) string {
	formatted := make([]string, 0, len(owners))
	for _, owner := range owners {
		name := strings.TrimSpace(owner.Name)
		if name == "" {
			continue
		}
		percent := owner.Percent
		if percent == nil && owner.RawPercent != "" {
			raw := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(owner.RawPercent), "%"))
			parsed, err := strconv.ParseFloat(strings.ReplaceAll(raw, ",", "."), 64)
			if err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
				percent = &parsed
			}
		}
		if percent != nil && !math.IsNaN(*percent) && !math.IsInf(*percent, 0) {
			name += fmt.Sprintf(" (%.1f%%)", *percent)
		} else if strings.TrimSpace(owner.RawPercent) != "" {
			raw := strings.TrimSpace(owner.RawPercent)
			if !strings.HasSuffix(raw, "%") {
				raw += "%"
			}
			name += " (" + raw + ")"
		}
		formatted = append(formatted, name)
	}
	return strings.Join(formatted, "; ")
}

func isNetworkCategory(category string) bool {
	return category == "Ownership" || category == "Directors" || category == "Related Entities"
}

func styleForFormat(styles workbookStyles, format domain.ValueFormat) (int, bool) {
	switch format {
	case domain.FormatCurrency:
		return styles.currency, true
	case domain.FormatPercent:
		return styles.percent, true
	case domain.FormatRatio:
		return styles.ratio, true
	case domain.FormatInteger:
		return styles.integer, true
	case domain.FormatText:
		return styles.text, true
	default:
		return 0, false
	}
}

func setCell(workbook *excelize.File, sheet, cell string, value any) error {
	if err := workbook.SetCellValue(sheet, cell, value); err != nil {
		return fmt.Errorf("set %s!%s: %w", sheet, cell, err)
	}
	return nil
}

func stringPointer(value string) *string {
	return &value
}
