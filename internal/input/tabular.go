package input

import (
	"fmt"
	"strings"
)

// TabularData is a normalized representation of a CSV, XLSX, or pasted table.
type TabularData struct {
	Headers       []string
	Rows          []map[string]string
	Encoding      string
	Separator     string
	SheetNames    []string
	SelectedSheet string
	SourceType    string
}

func uniqueHeaders(raw []string) []string {
	headers := make([]string, len(raw))
	used := make(map[string]struct{}, len(raw))
	for i, header := range raw {
		header = strings.TrimSpace(header)
		if header == "" {
			header = fmt.Sprintf("Column%d", i+1)
		}
		base := header
		for suffix := 2; ; suffix++ {
			if _, exists := used[header]; !exists {
				break
			}
			header = fmt.Sprintf("%s_%d", base, suffix)
		}
		headers[i] = header
		used[header] = struct{}{}
	}
	return headers
}

func mapRecords(headers []string, records [][]string) []map[string]string {
	rows := make([]map[string]string, 0, len(records))
	for _, record := range records {
		if isEmptyRecord(record) {
			continue
		}
		row := make(map[string]string, len(headers))
		for i, header := range headers {
			if i < len(record) {
				row[header] = record[i]
			} else {
				row[header] = ""
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func isEmptyRecord(record []string) bool {
	for _, value := range record {
		if strings.TrimSpace(value) != "" {
			return false
		}
	}
	return true
}
