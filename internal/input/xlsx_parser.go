package input

import (
	"bytes"
	"fmt"

	"github.com/xuri/excelize/v2"
)

// ListXLSXSheets returns the worksheet names in workbook order.
func ListXLSXSheets(data []byte) ([]string, error) {
	workbook, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("open XLSX workbook: %w", err)
	}
	defer workbook.Close()
	return workbook.GetSheetList(), nil
}

// ParseXLSX parses the selected worksheet, or the first worksheet containing data.
func ParseXLSX(data []byte, sheetName string) (*TabularData, error) {
	workbook, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("open XLSX workbook: %w", err)
	}
	defer workbook.Close()

	sheetNames := workbook.GetSheetList()
	if len(sheetNames) == 0 {
		return nil, fmt.Errorf("XLSX workbook contains no sheets")
	}
	if sheetName != "" {
		found := false
		for _, name := range sheetNames {
			if name == sheetName {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("XLSX sheet %q not found", sheetName)
		}
	} else {
		for _, name := range sheetNames {
			rows, err := workbook.GetRows(name)
			if err != nil {
				return nil, fmt.Errorf("read XLSX sheet %q: %w", name, err)
			}
			if hasNonEmptyRows(rows) {
				sheetName = name
				break
			}
		}
		if sheetName == "" {
			return nil, fmt.Errorf("XLSX workbook contains no non-empty sheets")
		}
	}

	rawRows, err := workbook.GetRows(sheetName)
	if err != nil {
		return nil, fmt.Errorf("read XLSX sheet %q: %w", sheetName, err)
	}
	headerIndex := -1
	for i, row := range rawRows {
		if !isEmptyRecord(row) {
			headerIndex = i
			break
		}
	}
	if headerIndex < 0 {
		return nil, fmt.Errorf("XLSX sheet %q contains no header row", sheetName)
	}

	maxColumns := len(rawRows[headerIndex])
	for _, row := range rawRows[headerIndex+1:] {
		if len(row) > maxColumns {
			maxColumns = len(row)
		}
	}
	rawHeaders := append([]string(nil), rawRows[headerIndex]...)
	for len(rawHeaders) < maxColumns {
		rawHeaders = append(rawHeaders, "")
	}
	headers := uniqueHeaders(rawHeaders)

	records := make([][]string, 0, len(rawRows)-headerIndex-1)
	for _, row := range rawRows[headerIndex+1:] {
		records = append(records, row)
	}
	return &TabularData{
		Headers:       headers,
		Rows:          mapRecords(headers, records),
		Encoding:      "XLSX",
		SheetNames:    append([]string(nil), sheetNames...),
		SelectedSheet: sheetName,
		SourceType:    "xlsx",
	}, nil
}

func hasNonEmptyRows(rows [][]string) bool {
	for _, row := range rows {
		if !isEmptyRecord(row) {
			return true
		}
	}
	return false
}
