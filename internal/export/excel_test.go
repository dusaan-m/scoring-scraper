package export

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/analytics"
	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"github.com/xuri/excelize/v2"
)

func TestBuildWorkbookSheetsTypesAndEnrichment(t *testing.T) {
	job, items := workbookFixture(t)
	workbook := buildTestWorkbook(t, job, items)

	wantSheets := []string{"Summary & Errors", "Analytics", "2024", "2023"}
	if got := workbook.GetSheetList(); !equalStrings(got, wantSheets) {
		t.Fatalf("sheet order = %q, want %q", got, wantSheets)
	}

	yearSheet := "2024"
	headers := readHeaders(t, workbook, yearSheet)
	assertHeaderOrder(t, headers, []string{
		"MB", "Naziv", "Account", "Region", "Stalna imovina", "Kapital",
		"Poslovni prihodi", "EBITDA", "Neto rezultat", "Broj zaposlenih",
		"Opsti racio likvidnosti (Acid test)", "EBITDA margin", "Custom Extra",
		"Ownership", "Directors", "Related Entities",
		"Status", "Errors/Warnings",
	})
	if countHeader(headers, "MB") != 1 || countHeader(headers, "Naziv") != 1 {
		t.Fatalf("original columns duplicated MB/Naziv: %q", headers)
	}
	if got := getCellString(t, workbook, yearSheet, "A4"); got != "00006666" {
		t.Errorf("MB = %q, want leading-zero string", got)
	}
	assertCellType(t, workbook, yearSheet, "A4", excelize.CellTypeSharedString)
	assertNumericCell(t, workbook, yearSheet, cellForHeader(t, headers, "Stalna imovina", 4), 1234.5)
	assertNumericCell(t, workbook, yearSheet, cellForHeader(t, headers, "EBITDA margin", 4), 0.3)
	assertNumericCell(t, workbook, yearSheet, cellForHeader(t, headers, "Opsti racio likvidnosti (Acid test)", 4), 1.25)
	assertNumericCell(t, workbook, yearSheet, cellForHeader(t, headers, "Custom Extra", 4), 7.5)
	assertNumericCell(t, workbook, yearSheet, cellForHeader(t, headers, "Broj zaposlenih", 4), 4)
	if got := getCellString(t, workbook, yearSheet, cellForHeader(t, headers, "Account", 4)); got != "A-17" {
		t.Errorf("enriched Account = %q, want A-17", got)
	}
	if got := getCellString(t, workbook, yearSheet, cellForHeader(t, headers, "Region", 4)); got != "Novi Sad" {
		t.Errorf("enriched Region = %q, want Novi Sad", got)
	}

	assertFrozenAndFiltered(t, workbook, yearSheet, 18, 4)
	assertFrozenAndFiltered(t, workbook, "Analytics", 16, 4)
}

func TestBuildWorkbookOmitsAnalyticsWithoutDerivedYears(t *testing.T) {
	job, items := workbookFixture(t)
	job.IncludeDerived = false
	workbook := buildTestWorkbook(t, job, items)
	if got := workbook.GetSheetList(); !equalStrings(got, []string{"Summary & Errors", "2024", "2023"}) {
		t.Fatalf("sheets with derived disabled = %q", got)
	}

	job.IncludeDerived = true
	job.SelectedYears = []int{2024, 2024}
	workbook = buildTestWorkbook(t, job, items)
	if got := workbook.GetSheetList(); !equalStrings(got, []string{"Summary & Errors", "2024"}) {
		t.Fatalf("sheets for one unique year = %q", got)
	}
}

func TestSummaryCountsMetadataAndErrorRows(t *testing.T) {
	job, items := workbookFixture(t)
	job.ID = "job-123"
	job.SourceFilename = "companies.xlsx"
	job.ProcessedCount = 2
	job.CacheHitCount = 5
	generatedAt := time.Date(2026, 11, 28, 23, 45, 0, 0, time.FixedZone("test", 3600))
	workbook := buildTestWorkbookAt(t, job, items, generatedAt)

	sheet := "Summary & Errors"
	for cell, want := range map[string]string{
		"B4":  "job-123",
		"B5":  "companies.xlsx",
		"B6":  "EUR",
		"B7":  "2024, 2023",
		"B8":  "2026-11-28T22:45:00Z",
		"B9":  "5",
		"B10": "0",
		"B13": "3",
		"B14": "3",
		"B15": "1",
		"B16": "1",
		"B17": "1",
		"A22": "00009999",
		"B22": "Failed Company",
		"C22": "Failed",
		"D22": "lookup failed; retry later",
		"A23": "00008888",
		"C23": "No Financial Data",
		"D23": "No financial data; empty response",
	} {
		if got := getCellString(t, workbook, sheet, cell); got != want {
			t.Errorf("%s = %q, want %q", cell, got, want)
		}
	}
	assertCellType(t, workbook, sheet, "A22", excelize.CellTypeSharedString)
}

func TestAnalyticsMatchesCompute(t *testing.T) {
	job, items := workbookFixture(t)
	workbook := buildTestWorkbook(t, job, items)
	sheet := "Analytics"
	headers := readHeaders(t, workbook, sheet)
	row := 4 // RowIndex 2 sorts after the failed and no-data rows.

	financials := fixtureFinancials()
	derived := analytics.Compute(financials, job.SelectedYears)
	for header, want := range map[string]*float64{
		"Revenue CAGR %":          derived.RevenueCAGR,
		"EBITDA CAGR %":           derived.EBITDACAGR,
		"Avg Revenue":             derived.AvgRevenue,
		"Avg EBITDA":              derived.AvgEBITDA,
		"Avg EBITDA Margin %":     derived.AvgEBITDAMargin,
		"Avg Employees":           derived.AvgEmployees,
		"Latest Revenue YoY %":    derived.LatestYoY["Poslovni prihodi"],
		"Latest EBITDA YoY %":     derived.LatestYoY["EBITDA"],
		"Latest Net Income YoY %": derived.LatestYoY["Neto rezultat"],
		"Latest Employees YoY %":  derived.LatestYoY["Broj zaposlenih"],
	} {
		cell := cellForHeader(t, headers, header, row)
		if want == nil {
			if got := getCellString(t, workbook, sheet, cell); got != "" {
				t.Errorf("%s = %q, want blank", header, got)
			}
			continue
		}
		assertNumericCell(t, workbook, sheet, cell, *want)
	}
	if got := getCellString(t, workbook, sheet, cellForHeader(t, headers, "Anomaly Flags", row)); got != strings.Join(derived.AnomalyFlags, "; ") {
		t.Errorf("anomaly flags = %q, want %q", got, strings.Join(derived.AnomalyFlags, "; "))
	}
	if got, want := getCellString(t, workbook, sheet, cellForHeader(t, headers, "Ownership", row)),
		"Marko Petrovic (60.0%); Alpha d.o.o. (40.0%)"; got != want {
		t.Errorf("ownership = %q, want %q", got, want)
	}
}

func TestYearSheetsBlankFinancialValuesForFailedAndNoData(t *testing.T) {
	job, items := workbookFixture(t)
	workbook := buildTestWorkbook(t, job, items)
	headers := readHeaders(t, workbook, "2024")
	for _, row := range []int{2, 3} {
		cell := cellForHeader(t, headers, "Stalna imovina", row)
		if got := getCellString(t, workbook, "2024", cell); got != "" {
			t.Errorf("unavailable financial cell %s = %q, want blank", cell, got)
		}
	}
}

func TestExportToFileAndSingleCompany(t *testing.T) {
	job, items := workbookFixture(t)
	path := filepath.Join(t.TempDir(), "nested", "result.xlsx")
	if err := ExportToFile(path, job, items, time.Now()); err != nil {
		t.Fatalf("ExportToFile() error = %v", err)
	}
	workbook, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatalf("open exported file: %v", err)
	}
	if got := workbook.GetSheetList()[0]; got != "Summary & Errors" {
		t.Errorf("first exported sheet = %q", got)
	}
	_ = workbook.Close()

	var buffer bytes.Buffer
	network := fixtureNetwork()
	if err := ExportSingleCompany(
		&buffer, "EUR", "00006666", "Hotel Mir", []int{2024, 2023},
		[]string{"Poslovni prihodi"}, fixtureFinancials(), &network, true,
	); err != nil {
		t.Fatalf("ExportSingleCompany() error = %v", err)
	}
	single, err := excelize.OpenReader(bytes.NewReader(buffer.Bytes()))
	if err != nil {
		t.Fatalf("open single-company workbook: %v", err)
	}
	defer single.Close()
	if got := single.GetSheetList(); !equalStrings(got, []string{"Summary & Errors", "Analytics", "2024", "2023"}) {
		t.Errorf("single-company sheets = %q", got)
	}
}

func TestWorkbookReportsInvalidJSON(t *testing.T) {
	job := domain.Job{SelectedYears: []int{2024}}
	item := domain.JobItem{RowIndex: 7, Status: domain.JobItemStatusSuccess, FinancialsJSON: "{"}
	if _, err := BuildWorkbook(job, []domain.JobItem{item}, time.Now()); err == nil {
		t.Fatal("BuildWorkbook() error = nil for malformed financial JSON")
	}
}

func TestNetworkOwnershipFallback(t *testing.T) {
	job := domain.Job{
		SelectedYears:      []int{2024},
		SelectedCategories: []string{"Ownership"},
	}
	item := domain.JobItem{
		RowIndex:      0,
		MB:            "00001234",
		Status:        domain.JobItemStatusSuccess,
		NetworkJSON:   `{"directors":["Jane Doe"]}`,
		OwnershipJSON: `[{"name":"Fallback Owner","percent":55,"raw_percent":"55%"}]`,
	}
	workbook := buildTestWorkbook(t, job, []domain.JobItem{item})
	headers := readHeaders(t, workbook, "2024")
	if got, want := getCellString(t, workbook, "2024", cellForHeader(t, headers, "Ownership", 2)),
		"Fallback Owner (55.0%)"; got != want {
		t.Errorf("fallback ownership = %q, want %q", got, want)
	}
}

func workbookFixture(t *testing.T) (domain.Job, []domain.JobItem) {
	t.Helper()
	financialsJSON, err := json.Marshal(fixtureFinancials())
	if err != nil {
		t.Fatal(err)
	}
	networkJSON, err := json.Marshal(fixtureNetwork())
	if err != nil {
		t.Fatal(err)
	}
	job := domain.Job{
		ID:             "fixture",
		SourceFilename: "source.xlsx",
		Currency:       "EUR",
		SelectedYears:  []int{2023, 2024, 2023},
		SelectedCategories: []string{
			"Ownership",
			"Custom Extra",
			"EBITDA margin",
			"Opsti racio likvidnosti (Acid test)",
			"Poslovni prihodi",
			"Broj zaposlenih",
			"Stalna imovina",
			"EBITDA",
			"Neto rezultat",
			"Kapital",
			"Related Entities",
			"Directors",
		},
		OriginalHeaders: []string{"Naziv", "Account", "MB", "Region", "naziv"},
		EnrichOriginal:  true,
		IncludeDerived:  true,
		TotalRows:       3,
		UniqueCompanies: 3,
		SuccessCount:    1,
		NoDataCount:     1,
		FailedCount:     1,
	}
	items := []domain.JobItem{
		{
			RowIndex: 2, MB: "00006666", Naziv: "Original Name", ResolvedName: "Hotel Mir",
			OriginalRow: map[string]string{"Account": "A-17", "Region": "Novi Sad"},
			Status:      domain.JobItemStatusSuccess, FinancialsJSON: string(financialsJSON),
			NetworkJSON: string(networkJSON),
		},
		{
			RowIndex: 0, MB: "00009999", Naziv: "Failed Company",
			Status: domain.JobItemStatusFailed, ErrorMessage: "lookup failed",
			Warnings: []string{"retry later"}, FinancialsJSON: string(financialsJSON),
		},
		{
			RowIndex: 1, MB: "00008888", Naziv: "No Data Company",
			Status: domain.JobItemStatusNoData, ErrorMessage: "No financial data",
			Warnings: []string{"empty response"}, FinancialsJSON: string(financialsJSON),
		},
	}
	return job, items
}

func fixtureFinancials() domain.FinancialTable {
	return domain.FinancialTable{
		"Stalna imovina": {2023: {Raw: "1.000,00"}, 2024: {Raw: "1.234,50"}},
		"Kapital":        {2023: {Raw: "100"}, 2024: {Raw: "-1"}},
		"Poslovni prihodi": {
			2023: {Raw: "100"},
			2024: {Raw: "200"},
		},
		"EBITDA": {
			2023: {Raw: "20"},
			2024: {Raw: "40"},
		},
		"Neto rezultat": {
			2023: {Raw: "10"},
			2024: {Raw: "-5"},
		},
		"Broj zaposlenih": {
			2023: {Raw: "2"},
			2024: {Raw: "4"},
		},
		"Opsti racio likvidnosti (Acid test)": {
			2023: {Raw: "1,20"},
			2024: {Raw: "1,25"},
		},
		"EBITDA margin": {
			2023: {Raw: "20%"},
			2024: {Raw: "30%"},
		},
		"Custom Extra": {2023: {Raw: "6,5"}, 2024: {Raw: "7,5"}},
	}
}

func fixtureNetwork() domain.NetworkData {
	sixty, forty := 60.0, 40.0
	return domain.NetworkData{
		Owners: []domain.Owner{
			{Name: "Marko Petrovic", Percent: &sixty},
			{Name: "Alpha d.o.o.", Percent: &forty},
		},
		Directors:       []string{"Marko Petrovic (Director)"},
		RelatedEntities: []string{"Beta d.o.o. (Related)"},
	}
}

func buildTestWorkbook(t *testing.T, job domain.Job, items []domain.JobItem) *excelize.File {
	t.Helper()
	return buildTestWorkbookAt(t, job, items, time.Now())
}

func buildTestWorkbookAt(t *testing.T, job domain.Job, items []domain.JobItem, generatedAt time.Time) *excelize.File {
	t.Helper()
	workbook, err := BuildWorkbook(job, items, generatedAt)
	if err != nil {
		t.Fatalf("BuildWorkbook() error = %v", err)
	}
	buffer, err := workbook.WriteToBuffer()
	if err != nil {
		t.Fatalf("serialize workbook: %v", err)
	}
	if err := workbook.Close(); err != nil {
		t.Fatalf("close generated workbook: %v", err)
	}
	workbook, err = excelize.OpenReader(bytes.NewReader(buffer.Bytes()))
	if err != nil {
		t.Fatalf("reopen generated workbook: %v", err)
	}
	t.Cleanup(func() {
		if err := workbook.Close(); err != nil {
			t.Errorf("close workbook: %v", err)
		}
	})
	return workbook
}

func readHeaders(t *testing.T, workbook *excelize.File, sheet string) []string {
	t.Helper()
	rows, err := workbook.GetRows(sheet)
	if err != nil {
		t.Fatalf("GetRows(%s): %v", sheet, err)
	}
	if len(rows) == 0 {
		t.Fatalf("%s has no rows", sheet)
	}
	return rows[0]
}

func cellForHeader(t *testing.T, headers []string, header string, row int) string {
	t.Helper()
	for i, value := range headers {
		if value == header {
			cell, err := excelize.CoordinatesToCellName(i+1, row)
			if err != nil {
				t.Fatalf("cell address: %v", err)
			}
			return cell
		}
	}
	t.Fatalf("header %q missing from %q", header, headers)
	return ""
}

func assertHeaderOrder(t *testing.T, headers, want []string) {
	t.Helper()
	if !equalStrings(headers, want) {
		t.Fatalf("headers = %q, want %q", headers, want)
	}
}

func countHeader(headers []string, expected string) int {
	count := 0
	for _, header := range headers {
		if header == expected {
			count++
		}
	}
	return count
}

func assertNumericCell(t *testing.T, workbook *excelize.File, sheet, cell string, want float64) {
	t.Helper()
	cellType, err := workbook.GetCellType(sheet, cell)
	if err != nil {
		t.Fatalf("GetCellType(%s!%s): %v", sheet, cell, err)
	}
	if cellType != excelize.CellTypeUnset && cellType != excelize.CellTypeNumber {
		t.Errorf("%s!%s type = %v, want a native numeric cell", sheet, cell, cellType)
	}
	got, err := workbook.GetCellValue(sheet, cell, excelize.Options{RawCellValue: true})
	if err != nil {
		t.Fatalf("GetCellValue(%s!%s): %v", sheet, cell, err)
	}
	var value float64
	if _, err := fmt.Sscan(got, &value); err != nil {
		t.Fatalf("%s!%s = %q, not numeric: %v", sheet, cell, got, err)
	}
	if math.Abs(value-want) > 1e-9 {
		t.Errorf("%s!%s = %v, want %v", sheet, cell, value, want)
	}
}

func assertCellType(t *testing.T, workbook *excelize.File, sheet, cell string, want excelize.CellType) {
	t.Helper()
	got, err := workbook.GetCellType(sheet, cell)
	if err != nil {
		t.Fatalf("GetCellType(%s!%s): %v", sheet, cell, err)
	}
	if got != want {
		t.Errorf("%s!%s type = %v, want %v", sheet, cell, got, want)
	}
}

func getCellString(t *testing.T, workbook *excelize.File, sheet, cell string) string {
	t.Helper()
	value, err := workbook.GetCellValue(sheet, cell)
	if err != nil {
		t.Fatalf("GetCellValue(%s!%s): %v", sheet, cell, err)
	}
	return value
}

func assertFrozenAndFiltered(t *testing.T, workbook *excelize.File, sheet string, columns, rows int) {
	t.Helper()
	panes, err := workbook.GetPanes(sheet)
	if err != nil {
		t.Fatalf("GetPanes(%s): %v", sheet, err)
	}
	if !panes.Freeze || panes.XSplit != 2 || panes.YSplit != 1 || panes.TopLeftCell != "C2" {
		t.Errorf("%s panes = %+v, want frozen 2x1 at C2", sheet, panes)
	}
	buffer, err := workbook.WriteToBuffer()
	if err != nil {
		t.Fatalf("write workbook for filter inspection: %v", err)
	}
	file, err := zip.NewReader(bytes.NewReader(buffer.Bytes()), int64(buffer.Len()))
	if err != nil {
		t.Fatalf("open workbook archive: %v", err)
	}
	sheetNumber := 0
	for i, name := range workbook.GetSheetList() {
		if name == sheet {
			sheetNumber = i + 1
			break
		}
	}
	if sheetNumber == 0 {
		t.Fatalf("missing sheet %s", sheet)
	}
	target := fmt.Sprintf("xl/worksheets/sheet%d.xml", sheetNumber)
	var contents string
	for _, entry := range file.File {
		if entry.Name != target {
			continue
		}
		reader, err := entry.Open()
		if err != nil {
			t.Fatalf("open %s: %v", target, err)
		}
		data, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatalf("read %s: %v", target, err)
		}
		contents = string(data)
		break
	}
	lastColumn, err := excelize.ColumnNumberToName(columns)
	if err != nil {
		t.Fatal(err)
	}
	expectedFilter := fmt.Sprintf(`<autoFilter ref="$A$1:$%s$%d"`, lastColumn, rows)
	if !strings.Contains(contents, expectedFilter) {
		t.Errorf("%s XML does not contain filter %q", sheet, expectedFilter)
	}
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func TestExportToFileLeavesNoTemporaryFiles(t *testing.T) {
	job, items := workbookFixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "result.xlsx")
	if err := ExportToFile(path, job, items, time.Now()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "result.xlsx" {
		t.Errorf("export directory entries = %v", entries)
	}
}
