package input

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

// ColumnMapping selects the columns containing company identifiers and names.
type ColumnMapping struct {
	MBColumn    string
	NazivColumn string
	Explicit    bool
}

// PreviewRow contains the validation outcome for one source data row.
type PreviewRow struct {
	RowIndex          int
	MB                string
	Naziv             string
	PrimaryIdentifier string
	IdentifierType    string
	OriginalRow       map[string]string
	Valid             bool
	Error             string
}

// CompanyGroup holds companies that share the same canonical identifier.
type CompanyGroup struct {
	Key            string
	IdentifierType string
	Representative domain.CompanyInput
	RowIndices     []int
}

// ValidationResult summarizes the validation and deduplication of a table.
type ValidationResult struct {
	IsValid            bool
	TotalRows          int
	ValidRows          int
	InvalidRows        int
	DuplicateCount     int
	UniqueCompanies    int
	Encoding           string
	Separator          string
	Headers            []string
	SheetNames         []string
	SelectedSheet      string
	SourceType         string
	MBColumn           string
	NazivColumn        string
	IdentifierStrategy string
	PreviewRows        []PreviewRow
	Companies          []domain.CompanyInput
	Errors             []string
	Warnings           []string
}

// DetectColumns finds likely business-register-number and company-name columns.
func DetectColumns(headers []string) (mbCol, nazivCol string) {
	mbCol = findHeader(headers, func(header string) bool {
		return header == "mb"
	})
	if mbCol == "" {
		mbCol = findHeader(headers, func(header string) bool {
			return strings.Contains(header, "matični") ||
				strings.Contains(header, "maticni") ||
				containsWord(header, "mb")
		})
	}

	nazivCol = findHeaderExcept(headers, mbCol, func(header string) bool {
		switch header {
		case "naziv", "ime", "name":
			return true
		default:
			return false
		}
	})
	if nazivCol == "" {
		nazivCol = findHeaderExcept(headers, mbCol, func(header string) bool {
			return strings.Contains(header, "naziv") ||
				strings.Contains(header, "ime") ||
				strings.Contains(header, "name") ||
				strings.Contains(header, "kompanija") ||
				strings.Contains(header, "firma")
		})
	}
	return mbCol, nazivCol
}

func findHeader(headers []string, match func(string) bool) string {
	for _, header := range headers {
		if match(strings.ToLower(strings.TrimSpace(header))) {
			return header
		}
	}
	return ""
}

func findHeaderExcept(headers []string, excluded string, match func(string) bool) string {
	for _, header := range headers {
		if header == excluded {
			continue
		}
		if match(strings.ToLower(strings.TrimSpace(header))) {
			return header
		}
	}
	return ""
}

func containsWord(value, word string) bool {
	for start := 0; start <= len(value)-len(word); {
		index := strings.Index(value[start:], word)
		if index < 0 {
			return false
		}
		start += index
		end := start + len(word)
		previousRune, _ := utf8.DecodeLastRuneInString(value[:start])
		nextRune, _ := utf8.DecodeRuneInString(value[end:])
		leftBoundary := start == 0 || !isWordRune(previousRune)
		rightBoundary := end == len(value) || !isWordRune(nextRune)
		if leftBoundary && rightBoundary {
			return true
		}
		start = end
	}
	return false
}

func isWordRune(char rune) bool {
	return unicode.IsLetter(char) || unicode.IsNumber(char)
}

// Validate checks a parsed table and extracts its valid company rows.
func Validate(table *TabularData, mapping ColumnMapping) *ValidationResult {
	result := &ValidationResult{}
	if table == nil {
		result.Errors = append(result.Errors, "input table is nil")
		return result
	}

	result.Encoding = table.Encoding
	result.Separator = table.Separator
	result.Headers = append([]string(nil), table.Headers...)
	result.SheetNames = append([]string(nil), table.SheetNames...)
	result.SelectedSheet = table.SelectedSheet
	result.SourceType = table.SourceType
	result.TotalRows = len(table.Rows)
	if len(table.Rows) == 0 {
		result.Errors = append(result.Errors, "input table contains no data rows")
		return result
	}

	mbColumn := mapping.MBColumn
	nazivColumn := mapping.NazivColumn
	if mbColumn != "" && !headerExists(table.Headers, mbColumn) {
		result.Errors = append(result.Errors, fmt.Sprintf("MB column %q was not found in the input headers", mbColumn))
		mbColumn = ""
	}
	if nazivColumn != "" && !headerExists(table.Headers, nazivColumn) {
		result.Errors = append(result.Errors, fmt.Sprintf("Naziv column %q was not found in the input headers", nazivColumn))
		nazivColumn = ""
	}

	if !mapping.Explicit {
		detectedMB, detectedNaziv := DetectColumns(table.Headers)
		if mapping.MBColumn == "" {
			mbColumn = detectedMB
		}
		if mapping.NazivColumn == "" {
			nazivColumn = detectedNaziv
		}
	}
	if mbColumn != "" && mbColumn == nazivColumn {
		result.Errors = append(result.Errors, fmt.Sprintf("MB and Naziv columns cannot both use %q", mbColumn))
		nazivColumn = ""
	}
	result.MBColumn = mbColumn
	result.NazivColumn = nazivColumn
	if mbColumn == "" && nazivColumn == "" {
		result.Errors = append(result.Errors, "no MB or Naziv column could be identified; select at least one identifier column")
		return result
	}

	result.PreviewRows = make([]PreviewRow, 0, min(len(table.Rows), 5))
	result.Companies = make([]domain.CompanyInput, 0, len(table.Rows))
	hasMB, hasNaziv := false, false
	for index, row := range table.Rows {
		rowIndex := index + 1
		mb := ""
		if mbColumn != "" {
			mb = NormalizeMB(row[mbColumn])
		}
		naziv := ""
		if nazivColumn != "" {
			naziv = NormalizeNaziv(row[nazivColumn])
		}

		primaryIdentifier, identifierType := mb, "mb"
		if primaryIdentifier == "" {
			primaryIdentifier, identifierType = naziv, "naziv"
		}
		originalRow := copyRow(row)
		preview := PreviewRow{
			RowIndex:          rowIndex,
			MB:                mb,
			Naziv:             naziv,
			PrimaryIdentifier: primaryIdentifier,
			IdentifierType:    identifierType,
			OriginalRow:       originalRow,
			Valid:             primaryIdentifier != "",
		}
		if !preview.Valid {
			preview.Error = "both MB and Naziv are empty"
			result.InvalidRows++
		} else {
			result.ValidRows++
			hasMB = hasMB || mb != ""
			hasNaziv = hasNaziv || naziv != ""
			result.Companies = append(result.Companies, domain.CompanyInput{
				RowIndex:          rowIndex,
				MB:                mb,
				Naziv:             naziv,
				PrimaryIdentifier: primaryIdentifier,
				IdentifierType:    identifierType,
				OriginalRow:       originalRow,
			})
		}
		if len(result.PreviewRows) < 5 {
			result.PreviewRows = append(result.PreviewRows, preview)
		}
	}

	switch {
	case hasMB && hasNaziv:
		result.IdentifierStrategy = "both"
	case hasMB:
		result.IdentifierStrategy = "mb"
	case hasNaziv:
		result.IdentifierStrategy = "naziv"
	}

	groups := Deduplicate(result.Companies)
	result.UniqueCompanies = len(groups)
	result.DuplicateCount = result.ValidRows - result.UniqueCompanies
	if result.InvalidRows > 0 {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("%d row(s) were skipped because both MB and Naziv are empty", result.InvalidRows))
	}
	if result.DuplicateCount > 0 {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("%d duplicate row(s) found across %d unique companies", result.DuplicateCount, result.UniqueCompanies))
	}
	result.IsValid = len(result.Errors) == 0 && result.ValidRows > 0
	return result
}

func copyRow(row map[string]string) map[string]string {
	copied := make(map[string]string, len(row))
	for column, value := range row {
		copied[column] = value
	}
	return copied
}

func headerExists(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// Deduplicate groups companies by their canonical identifier, preserving input order.
func Deduplicate(companies []domain.CompanyInput) []CompanyGroup {
	groups := make([]CompanyGroup, 0, len(companies))
	groupIndexes := make(map[string]int, len(companies))
	for _, company := range companies {
		key, identifierType := CanonicalDedupKey(company.MB, company.Naziv)
		if key == "" {
			continue
		}
		groupKey := identifierType + "\x00" + key
		groupIndex, exists := groupIndexes[groupKey]
		if !exists {
			groupIndex = len(groups)
			groupIndexes[groupKey] = groupIndex
			groups = append(groups, CompanyGroup{
				Key:            key,
				IdentifierType: identifierType,
				Representative: company,
			})
		}
		groups[groupIndex].RowIndices = append(groups[groupIndex].RowIndices, company.RowIndex)
	}
	return groups
}
