package input

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
	"golang.org/x/text/encoding/charmap"
)

func TestDetectColumns(t *testing.T) {
	tests := []struct {
		name      string
		headers   []string
		wantMB    string
		wantNaziv string
	}{
		{
			name:      "prefers exact names and keeps columns distinct",
			headers:   []string{"Matični broj", "Name", "MB", "Naziv"},
			wantMB:    "MB",
			wantNaziv: "Name",
		},
		{
			name:      "matches Serbian labels case insensitively",
			headers:   []string{"Broj MATIČNI subjekta", "Poslovno ime"},
			wantMB:    "Broj MATIČNI subjekta",
			wantNaziv: "Poslovno ime",
		},
		{
			name:    "does not match mb within another word",
			headers: []string{"Number", "Description"},
		},
		{
			name:    "does not assign one matching header twice",
			headers: []string{"Matični naziv"},
			wantMB:  "Matični naziv",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mbColumn, nazivColumn := DetectColumns(test.headers)
			if mbColumn != test.wantMB || nazivColumn != test.wantNaziv {
				t.Errorf("DetectColumns() = (%q, %q), want (%q, %q)",
					mbColumn, nazivColumn, test.wantMB, test.wantNaziv)
			}
		})
	}
}

func TestValidateExampleCSVFixture(t *testing.T) {
	path := filepath.Join("testdata", "Pretraga_8.7.2025._12_09.csv")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	table, err := ParseCSV(data)
	if err != nil {
		t.Fatalf("ParseCSV(fixture): %v", err)
	}
	result := Validate(table, ColumnMapping{})
	if !result.IsValid {
		t.Fatalf("Validate(fixture) invalid: errors=%q warnings=%q", result.Errors, result.Warnings)
	}
	if result.TotalRows != 131 || result.ValidRows != 131 {
		t.Errorf("row counts = total %d, valid %d; want 131 each", result.TotalRows, result.ValidRows)
	}
	if result.MBColumn != "MB" || result.NazivColumn != "Naziv" {
		t.Errorf("selected columns = (%q, %q), want (MB, Naziv)", result.MBColumn, result.NazivColumn)
	}
	if len(result.Companies) == 0 || result.Companies[0].MB != "00006666" {
		t.Fatalf("first company = %#v, want MB 00006666 with leading zeros", result.Companies)
	}
	for _, column := range []string{"Opština", "PIB"} {
		if _, exists := result.Companies[0].OriginalRow[column]; !exists {
			t.Errorf("first OriginalRow does not include %q", column)
		}
	}
	if len(result.PreviewRows) != 5 {
		t.Errorf("PreviewRows has %d rows, want 5", len(result.PreviewRows))
	}
	if result.UniqueCompanies != len(Deduplicate(result.Companies)) {
		t.Errorf("UniqueCompanies = %d, want deduplication count %d",
			result.UniqueCompanies, len(Deduplicate(result.Companies)))
	}
}

func TestValidateColumnMappingOverrides(t *testing.T) {
	table := &TabularData{
		Headers: []string{"RegBroj", "Firma"},
		Rows: []map[string]string{
			{"RegBroj": `="00006666"`, "Firma": "Hotel Mir"},
		},
	}
	result := Validate(table, ColumnMapping{MBColumn: "RegBroj"})
	if !result.IsValid {
		t.Fatalf("Validate(mapped table) invalid: errors=%q", result.Errors)
	}
	if result.MBColumn != "RegBroj" || result.NazivColumn != "Firma" {
		t.Errorf("selected columns = (%q, %q), want (RegBroj, Firma)",
			result.MBColumn, result.NazivColumn)
	}
	if result.Companies[0].MB != "00006666" || result.Companies[0].Naziv != "Hotel Mir" {
		t.Errorf("company = %#v, want normalized values", result.Companies[0])
	}

	result = Validate(table, ColumnMapping{MBColumn: "Missing", NazivColumn: "Firma"})
	if result.IsValid || len(result.Errors) == 0 {
		t.Errorf("invalid override result = %#v, want IsValid false and an error", result)
	}

	explicitMBOnly := Validate(table, ColumnMapping{MBColumn: "RegBroj", NazivColumn: "", Explicit: true})
	if !explicitMBOnly.IsValid {
		t.Fatalf("Validate(explicit MB only) invalid: errors=%q", explicitMBOnly.Errors)
	}
	if explicitMBOnly.MBColumn != "RegBroj" || explicitMBOnly.NazivColumn != "" || explicitMBOnly.IdentifierStrategy != "mb" {
		t.Errorf("explicit MB-only mapping = (%q, %q, %q), want (RegBroj, '', mb)",
			explicitMBOnly.MBColumn, explicitMBOnly.NazivColumn, explicitMBOnly.IdentifierStrategy)
	}
	if explicitMBOnly.Companies[0].MB != "00006666" || explicitMBOnly.Companies[0].Naziv != "" {
		t.Errorf("explicit MB-only company = %#v, want empty Naziv", explicitMBOnly.Companies[0])
	}
}

func TestDeduplicateGroupsCanonicalIdentifiersInOrder(t *testing.T) {
	companies := []domain.CompanyInput{
		{RowIndex: 1, MB: `="00006666"`, Naziv: "First"},
		{RowIndex: 2, Naziv: "Hotel Mir"},
		{RowIndex: 3, MB: "00006666", Naziv: "Different name"},
		{RowIndex: 4, Naziv: "hOTEL   mIR"},
		{RowIndex: 5, MB: "00007777", Naziv: "Last"},
	}
	groups := Deduplicate(companies)
	if len(groups) != 3 {
		t.Fatalf("Deduplicate() returned %d groups, want 3: %#v", len(groups), groups)
	}
	if groups[0].Key != "00006666" || groups[0].IdentifierType != "mb" ||
		groups[0].Representative.RowIndex != 1 || !equalInts(groups[0].RowIndices, []int{1, 3}) {
		t.Errorf("first group = %#v, want first MB group with rows [1 3]", groups[0])
	}
	if groups[1].Key != "hotel mir" || groups[1].IdentifierType != "naziv" ||
		groups[1].Representative.RowIndex != 2 || !equalInts(groups[1].RowIndices, []int{2, 4}) {
		t.Errorf("second group = %#v, want name group with rows [2 4]", groups[1])
	}
	if groups[2].Key != "00007777" || !equalInts(groups[2].RowIndices, []int{5}) {
		t.Errorf("third group = %#v, want final single-row group", groups[2])
	}
}

func TestValidateMixedRowsAndSingleIdentifierColumns(t *testing.T) {
	mixed := &TabularData{
		Headers: []string{"MB", "Naziv"},
		Rows: []map[string]string{
			{"MB": "", "Naziv": ""},
			{"MB": "00006666", "Naziv": ""},
			{"MB": "", "Naziv": " Hotel   Mir "},
			{"MB": `="00006666"`, "Naziv": "Hotel Mir"},
		},
	}
	result := Validate(mixed, ColumnMapping{})
	if !result.IsValid || result.TotalRows != 4 || result.ValidRows != 3 || result.InvalidRows != 1 {
		t.Errorf("mixed validation = %#v, want three valid rows and one invalid row", result)
	}
	if result.IdentifierStrategy != "both" {
		t.Errorf("IdentifierStrategy = %q, want both", result.IdentifierStrategy)
	}
	if result.PreviewRows[0].Valid || result.PreviewRows[0].Error == "" ||
		result.PreviewRows[1].IdentifierType != "mb" ||
		result.PreviewRows[2].IdentifierType != "naziv" {
		t.Errorf("preview rows do not reflect empty, MB-only and name-only rows: %#v", result.PreviewRows)
	}
	if result.DuplicateCount != 1 || result.UniqueCompanies != 2 || len(result.Warnings) == 0 {
		t.Errorf("deduplication and warnings = duplicates %d, unique %d, warnings %q",
			result.DuplicateCount, result.UniqueCompanies, result.Warnings)
	}

	mbOnly := Validate(&TabularData{
		Headers: []string{"MB"},
		Rows:    []map[string]string{{"MB": "00006666"}},
	}, ColumnMapping{})
	if !mbOnly.IsValid || mbOnly.IdentifierStrategy != "mb" || mbOnly.NazivColumn != "" {
		t.Errorf("MB-only validation = %#v", mbOnly)
	}

	nazivOnly := Validate(&TabularData{
		Headers: []string{"Naziv"},
		Rows:    []map[string]string{{"Naziv": "Hotel Mir"}},
	}, ColumnMapping{})
	if !nazivOnly.IsValid || nazivOnly.IdentifierStrategy != "naziv" || nazivOnly.MBColumn != "" {
		t.Errorf("Naziv-only validation = %#v", nazivOnly)
	}
}

func TestValidateWindows1250CSV(t *testing.T) {
	encoded, err := charmap.Windows1250.NewEncoder().Bytes([]byte("MB,Naziv\n00006666,ČĆŽŠĐ Hotel\n"))
	if err != nil {
		t.Fatalf("encode Windows-1250 CSV: %v", err)
	}
	table, err := ParseCSV(encoded)
	if err != nil {
		t.Fatalf("ParseCSV(Windows-1250): %v", err)
	}
	result := Validate(table, ColumnMapping{})
	if !result.IsValid || result.Encoding != "Windows-1250" {
		t.Fatalf("Windows-1250 validation = %#v", result)
	}
	if result.Companies[0].MB != "00006666" || result.Companies[0].Naziv != "ČĆŽŠĐ Hotel" {
		t.Errorf("decoded company = %#v", result.Companies[0])
	}
}

func TestValidateEmptyAndUnrecognizedTables(t *testing.T) {
	if result := Validate(nil, ColumnMapping{}); result.IsValid || len(result.Errors) == 0 {
		t.Errorf("Validate(nil) = %#v, want a clear error", result)
	}
	if result := Validate(&TabularData{Headers: []string{"Other"}, Rows: []map[string]string{{"Other": "value"}}}, ColumnMapping{}); result.IsValid || len(result.Errors) == 0 {
		t.Errorf("Validate(unrecognized columns) = %#v, want a clear error", result)
	}
	if result := Validate(&TabularData{Headers: []string{"MB"}}, ColumnMapping{}); result.IsValid || len(result.Errors) == 0 {
		t.Errorf("Validate(no rows) = %#v, want a clear error", result)
	}
}

func equalInts(left, right []int) bool {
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
